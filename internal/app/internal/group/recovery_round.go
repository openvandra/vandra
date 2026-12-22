package group

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/Bowl42/vandra/internal/app/internal/consensus"
	"github.com/Bowl42/vandra/internal/app/internal/registrar"
)

type candidate struct {
	plan         RecoveryPlan
	image, audit []byte
	cut          cut
	nonce        string
	// began is when the round started, on the kernel's clock.
	began time.Duration
}

// sealWindow bounds sealing a plan with all its members. One that stays out
// of reach fails the attempt, which is then aborted.
var sealWindow = 30 * time.Second

func (n *Node) ownRound() error {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.repair.busy {
		return consensus.ErrBusy
	}
	if n.failed != nil || n.repair.fence != nil || n.retired() {
		return registrar.ErrUnavailable
	}
	if n.cfg.Peers == nil || n.cfg.Exchange == nil || n.cfg.LoadLocal == nil || n.cfg.Witness || n.m == nil || !n.member() {
		return ErrNotMember
	}
	n.repair.busy = true
	return nil
}

func (n *Node) releaseRound() { n.mu.Lock(); n.repair.busy = false; n.mu.Unlock() }

func (n *Node) PreviewRecovery(ctx context.Context, req RecoveryRequest) (RecoveryPlan, error) {
	if err := n.ownRound(); err != nil {
		return RecoveryPlan{}, err
	}
	defer n.releaseRound()
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return RecoveryPlan{}, err
	}
	serial, err := n.nextSerial(ctx)
	if err != nil {
		return RecoveryPlan{}, err
	}
	seed := RecoveryPlan{Serial: serial, RecoveryRequest: req, Network: n.cfg.Network, Attempt: newIncarnation(), Public: pub}
	c, err := n.round(ctx, seed)
	if err != nil {
		return RecoveryPlan{}, err
	}
	n.mu.Lock()
	if n.incarnation != c.cut.Run || n.cfg.RosterVersion() != c.cut.Roster || ctx.Err() != nil {
		n.mu.Unlock()
		return RecoveryPlan{}, ErrChanged
	}
	n.repair.preview = &c.plan
	n.repair.key = key
	n.repair.until = time.Now().Add(5 * time.Minute)
	n.mu.Unlock()
	b, err := json.Marshal(c.plan)
	if err != nil {
		return RecoveryPlan{}, err
	}
	var plan RecoveryPlan
	err = json.Unmarshal(b, &plan)
	return plan, err
}

func (n *Node) round(parent context.Context, seed RecoveryPlan) (candidate, error) {
	ctx, cancel := context.WithTimeout(parent, 90*time.Second)
	defer cancel()
	n.mu.Lock()
	run, began := n.incarnation, n.cfg.Clock.Now()
	n.mu.Unlock()
	c := candidate{nonce: newIncarnation(), began: began}
	p := &c.plan
	p.Serial = seed.Serial
	p.RecoveryRequest, p.Network, p.Attempt, p.Public = seed.RecoveryRequest, seed.Network, seed.Attempt, seed.Public
	p.Missing = map[uint64]int64{}
	// Read before the roster, so a change between the two is refused below.
	roster := n.cfg.RosterVersion()
	peers := append(slices.Clone(n.cfg.Peers()), n.cfg.Self)
	slices.Sort(peers)
	if len(peers) > maxPeers || peers[0] == 0 || len(slices.Compact(slices.Clone(peers))) != len(peers) {
		return c, ErrEvidence
	}
	var held registrar.Restrictions
	answers := n.probePeers(ctx, peers, c.nonce, p.Attempt)
	for index, id := range peers {
		answer := answers[index]
		r, err, timedOut := answer.reply, answer.err, answer.silent
		if err != nil {
			if ctx.Err() != nil {
				return c, ctx.Err()
			}
			if !timedOut || id == n.cfg.Self || errors.Is(err, ErrEvidence) {
				return c, err
			}
			n.mu.Lock()
			t, up := max(n.heard[id], n.asked[id]), n.heardSince(id, began)
			n.mu.Unlock()
			if up {
				return c, ErrEvidence
			}
			p.Missing[id] = t.Milliseconds()
			continue
		}
		if r.Source.Node != id || len(r.Source.Lineage) > 64 || len(r.Source.Members) > maxPeers || len(r.Source.Voters) > maxPeers || len(r.Source.Outgoing) > maxPeers {
			return c, ErrEvidence
		}
		p.Survivors = append(p.Survivors, r.Source)
		if r.Source.Nonmember {
			continue
		}
		audit, err := n.pages(ctx, id, request{Kind: "audit", Nonce: c.nonce}, r.Source.Audit, maxRecoveryAudit-len(c.audit))
		if err != nil {
			return c, err
		}
		c.audit = append(c.audit, audit...)
		b, err := n.pages(ctx, id, request{Kind: "held", Nonce: c.nonce}, r.Source.Restrictions, 9<<20)
		if err != nil {
			return c, err
		}
		h, err := registrar.DecodeRestrictions(b)
		if err != nil {
			return c, ErrEvidence
		}
		if code := held.Merge(h); code != registrar.CodeOK {
			return c, (registrar.Result{Code: code}).Err()
		}
	}
	if err := ctx.Err(); err != nil {
		return c, err
	}
	if err := p.selectSource(n.cfg.Self); err != nil {
		return c, err
	}
	var source Survivor
	for _, s := range p.Survivors {
		if s.Node == p.Source {
			source = s
		}
	}
	b, err := n.pages(ctx, p.Source, request{Kind: "image", Nonce: c.nonce}, source.Image, 16<<20)
	if err != nil {
		return c, err
	}
	m, err := registrar.DecodeMachine(b)
	if err != nil || m.Epoch != p.Predecessor || m.Applied != p.Base {
		return c, ErrEvidence
	}
	winner := m.History()
	for _, s := range p.Survivors {
		if s.Nonmember || s.Node == p.Source {
			continue
		}
		if s.Epoch != p.Predecessor {
			image, err := n.pages(ctx, s.Node, request{Kind: "image", Nonce: c.nonce}, s.Image, 16<<20)
			if err != nil {
				return c, err
			}
			losing := probeImage{source: s, image: image, audit: c.audit}
			if err := losing.auditFork(*p); err != nil {
				return c, err
			}
			c.audit = losing.audit
		}
		data, err := n.pages(ctx, s.Node, request{Kind: "history", Nonce: c.nonce}, s.History, 512<<10)
		if err != nil {
			return c, err
		}
		var history registrar.History
		if json.Unmarshal(data, &history) != nil {
			return c, ErrEvidence
		}
		if err := winner.Compare(history, s.Node, &held); err != nil {
			return c, err
		}
	}
	p.ForkAudit = sha256.Sum256(c.audit)
	if err = m.FoldRestrictions(held); err != nil {
		return c, err
	}
	// A reservation is needed only after the entire evidence fold succeeds.
	if err = c.reserveMembers(ctx, n, "reserve"); err != nil {
		return c, err
	}
	if err = p.validate(); err != nil {
		return c, err
	}
	p.compactEvidence()
	manifest, err := json.Marshal(p)
	if err != nil || len(manifest) > 216<<10 {
		return c, registrar.ErrFull
	}
	if err = m.Recover(p.Epoch, p.Digest()); err != nil {
		return c, err
	}
	for _, s := range p.Survivors {
		if s.Epoch == p.Predecessor && len(s.Members) > 0 {
			if err = m.BeginMembership(s.Members, p.Members); err != nil {
				return c, err
			}
			break
		}
	}
	c.image = m.Encode()
	if len(c.image) == 0 || len(c.image) > 16<<20 {
		return c, registrar.ErrFull
	}
	p.Image = sha256.Sum256(c.image)
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.incarnation != run || n.repair.probe == nil || n.repair.probe.nonce != c.nonce {
		return c, ErrChanged
	}
	c.cut = n.repair.probe.cut
	if c.cut.Roster != roster {
		return c, ErrChanged
	}
	// A Node left out may have been heard from while others gave evidence.
	if n.heardAny(p.Missing, began) {
		return c, ErrEvidence
	}
	return c, ctx.Err()
}

// heardSince reports whether id was heard from within heardWithin before a
// round began, or at any time after: how long the round takes does not make
// a Node silent.
func (n *Node) heardSince(id uint64, began time.Duration) bool {
	for _, times := range []map[uint64]time.Duration{n.heard, n.asked} {
		if t, ok := times[id]; ok && began-t < heardWithin {
			return true
		}
	}
	return false
}

func (n *Node) heardAny(missing map[uint64]int64, began time.Duration) bool {
	for id := range missing {
		if n.heardSince(id, began) {
			return true
		}
	}
	return false
}

func (c *candidate) reserveMembers(ctx context.Context, n *Node, kind string) error {
	p := &c.plan
	if kind == "seal" {
		if err := n.prepare(ctx, *p); err != nil {
			return err
		}
	}
	order := make([]int, 0, len(p.Members))
	for i, m := range p.Members {
		if m.ID == n.cfg.Self {
			order = append(order, i)
		}
	}
	for i, m := range p.Members {
		if m.ID != n.cfg.Self {
			order = append(order, i)
		}
	}
	for _, i := range order {
		m := p.Members[i]
		r := reservation{Serial: p.Serial, Attempt: p.Attempt, Epoch: p.Epoch, Key: p.Public}
		if kind == "seal" {
			r.Plan = p.Digest()
			r.Raft = m.Raft
		}
		out, err := n.call(ctx, m.ID, request{Kind: kind, Nonce: c.nonce, Reservation: r})
		if err != nil {
			return err
		}
		if kind == "seal" && out.Raft != m.Raft {
			return ErrChanged
		}
		if kind == "seal" && m.ID == n.cfg.Self {
			c.cut.Version++
		}
		p.Members[i].Raft = out.Raft
	}
	return nil
}

// probeWindow is how long a Node is asked for its evidence before it
// counts as silent.
const probeWindow = 3 * time.Second

type probeResult struct {
	reply  reply
	err    error
	silent bool
}

// Slots belong to this round. No completion channel can be closed by a
// competing caller or confused with a successful partial quorum.
func (n *Node) probePeers(ctx context.Context, peers []uint64, nonce, attempt string) []probeResult {
	results := make([]probeResult, len(peers))
	slots := make(chan int, len(peers))
	for i := range peers {
		slots <- i
	}
	close(slots)
	var workers sync.WaitGroup
	for range min(16, len(peers)) {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for i := range slots {
				probe, stop := context.WithTimeout(ctx, probeWindow)
				r, err := n.call(probe, peers[i], request{Nonce: nonce, Kind: "probe", Reservation: reservation{Attempt: attempt}})
				results[i] = probeResult{r, err, errors.Is(err, context.DeadlineExceeded) && errors.Is(probe.Err(), context.DeadlineExceeded)}
				stop()
			}
		}()
	}
	workers.Wait()
	return results
}
