package group

import (
	"cmp"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/openvandra/vandra/internal/app/internal/consensus"
	"github.com/openvandra/vandra/internal/app/internal/registrar"
)

const pageSize = 256 << 10

type tailSource interface {
	PinTail() (uint64, func(uint64, int) ([]consensus.Entry, uint64, error))
	VoterSets() ([]uint64, []uint64)
}

type cut struct {
	Version, Roster           uint64
	Run                       string
	Applied, Conf, Tail, Held uint64
	Epoch                     consensus.Epoch
}

type probeImage struct {
	source                      Survivor
	cut                         cut
	image, held, history, audit []byte
	owner                       uint64
	nonce, attempt              string
	expires                     time.Time
}

type reservation struct {
	Serial  uint64
	Floor   uint64
	Aborted bool
	Attempt string
	Epoch   consensus.Epoch
	Raft    uint64
	Key     []byte
	Plan    [32]byte
	Expires int64
}

type recoveryState struct {
	preparing       *preparation
	abortQueue      []abortTarget
	serial, version uint64
	aborting        bool
	tailWorkers     int
	checking        bool
	history         map[opKey]RecoveryResult
	fence           *adoption
	installed       *decision
	root            string
	barrier         *read
	barrierConf     uint64
	contact         int
	busy            bool
	scan            *evidenceScan
	probe           *probeImage
	preview         *RecoveryPlan
	key             ed25519.PrivateKey
	until           time.Time
	reservations    map[uint64]reservation
}

// cutLocked is taken under both locks. They do not hold the roster still, so
// its version is read here, never before them.
func (n *Node) cutLocked() cut {
	p, ok := n.cons.(tailSource)
	if !ok || n.m == nil || n.failed != nil {
		return cut{}
	}
	version, _ := p.PinTail()
	return cut{n.repair.version, n.cfg.RosterVersion(), n.incarnation, n.m.Applied, n.cons.Status().Conf, version, n.local.version, n.m.Epoch}
}

// asker names one probe: its retries carry the same nonce and attempt.
type asker struct {
	node           uint64
	nonce, attempt string
}

// errScanning is a retry whose first attempt's scan is still running.
var errScanning = errors.New("group: the evidence is still being scanned")

// evidenceScan is the one capture under way.
type evidenceScan struct {
	asker asker
	done  chan struct{}
	// image and err are set before done is closed.
	image *probeImage
	err   error
}

func (s *evidenceScan) wait(ctx context.Context) (*probeImage, error) {
	select {
	case <-s.done:
		return s.image, s.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// pinned is what a capture takes under the locks and reads without them.
type pinned struct {
	token     cut
	source    Survivor
	tail      func(uint64, int) ([]consensus.Entry, uint64, error)
	held      registrar.Restrictions
	committed registrar.Restrictions
	history   registrar.History
	frozen    *registrar.Machine
}

// capture scans this Node's evidence for from. A large state outlasts a
// remote asker's first attempts, so its scan runs for a whole probe window
// whatever becomes of the attempt. A retry is told at once that it is still
// running, and gets its result once it is done. Anyone else is told busy.
func (n *Node) capture(ctx context.Context, from uint64, nonce, attempt string) (*probeImage, error) {
	who := asker{from, nonce, attempt}
	n.mu.Lock()
	if s := n.repair.scan; s != nil && s.asker == who {
		n.mu.Unlock()
		return nil, errScanning
	}
	if n.repair.scan != nil || n.repair.tailWorkers >= 4 {
		n.mu.Unlock()
		return nil, consensus.ErrBusy
	}
	if n.m == nil || n.retired() {
		n.mu.Unlock()
		return nil, ErrNotMember
	}
	p, ok := n.cons.(tailSource)
	if !ok || n.failed != nil || n.join != nil {
		n.mu.Unlock()
		return nil, ErrEvidence
	}
	_, tail := p.PinTail()
	if tail == nil {
		n.mu.Unlock()
		return nil, ErrEvidence
	}
	ms := n.cons.Members()
	if len(ms) > maxPeers || !slices.ContainsFunc(ms, func(m consensus.Member) bool { return m.ID == from }) {
		n.mu.Unlock()
		return nil, ErrEvidence
	}
	slices.SortFunc(ms, func(a, b consensus.Member) int { return cmp.Compare(a.ID, b.ID) })
	voters, out := p.VoterSets()
	lineage := n.ancestry()
	n.local.mu.Lock()
	token := n.cutLocked()
	h := n.local.held
	closed := n.local.closed()
	n.local.mu.Unlock()
	if closed {
		n.mu.Unlock()
		return nil, ErrEvidence
	}
	if p := n.repair.probe; p != nil && who == (asker{p.owner, p.nonce, p.attempt}) && p.cut == token && time.Now().Before(p.expires) {
		n.mu.Unlock()
		return p, nil
	}
	source := Survivor{Node: n.cfg.Self, Epoch: token.Epoch, Applied: token.Applied, Conf: token.Conf, Members: ms, Voters: voters, Outgoing: out, Lineage: lineage}
	pin := pinned{token, source, tail, h, n.m.Restrictions(), n.m.History(), n.m.Freeze()}
	s := &evidenceScan{asker: who, done: make(chan struct{})}
	n.repair.scan = s
	n.mu.Unlock()
	run := func(ctx context.Context) {
		s.image, s.err = n.scanEvidence(ctx, pin, who)
		n.mu.Lock()
		n.repair.scan = nil
		n.mu.Unlock()
		close(s.done)
	}
	if from == n.cfg.Self {
		run(ctx)
		return s.image, s.err
	}
	go func() {
		ctx, stop := context.WithTimeout(context.WithoutCancel(ctx), probeWindow)
		defer stop()
		run(ctx)
	}()
	return s.wait(ctx)
}

func (n *Node) scanEvidence(ctx context.Context, pin pinned, who asker) (*probeImage, error) {
	token, s, h, committed, frozen := pin.token, pin.source, pin.held, pin.committed, pin.frozen
	image := frozen.Encode()
	if len(image) == 0 || len(image) > 16<<20 {
		return nil, registrar.ErrFull
	}
	s.Image = sha256.Sum256(image)
	// Bind source values separately, including those hidden by a higher hi.
	hash := sha256.New()
	if err := json.NewEncoder(hash).Encode(h); err != nil {
		return nil, err
	}
	if code := committed.Merge(h); code != registrar.CodeOK {
		return nil, (registrar.Result{Code: code}).Err()
	}
	boundary := lossRecord{Node: s.Node, Epoch: s.Epoch, Applied: s.Applied}
	audit, err := appendLoss(nil, boundary)
	if err != nil {
		return nil, err
	}
	for cursor := token.Applied; ; {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		entries, next, err := n.scanPage(ctx, pin.tail, cursor)
		if err != nil {
			return nil, err
		}
		for _, e := range entries {
			s.UnknownThrough = e.Index
			if err := json.NewEncoder(hash).Encode(e); err != nil {
				return nil, err
			}
			proposal, ok := registrar.DecodeProposal(e.Data)
			if !ok || proposal.Command.Kind != registrar.KindRestrict {
				record := boundary
				record.Index = e.Index
				record.Unknown = !ok || len(proposal.Op) > registrar.MaxOp || proposal.Op == ""
				if !record.Unknown {
					record.Op = proposal.Op
				}
				audit, err = appendLoss(audit, record)
				if err != nil {
					return nil, err
				}
				continue
			}
			c := proposal.Command
			var d registrar.Delta
			if c.Key != registrar.InstancePrefix+c.Instance || json.Unmarshal(c.Value, &d) != nil || !d.Valid(c.Instance, c.Generation) {
				return nil, ErrEvidence
			}
			if frozen.Stale(c.Instance, c.Generation, d) || (d.Record == nil || d.Record.Effect != "purge") && committed.Retired[c.Instance+"/"+c.Generation] {
				continue
			}
			var code string
			if r := d.Record; r != nil && r.Effect == "revoke" && committed.Blocked(c.Instance, c.Generation) {
				continue
			}
			if d.Record == nil || d.Record.Effect == "isolate" {
				code = committed.MergeIsolation(c.Instance, c.Generation, d.Evidence, d.Record)
			} else {
				code = committed.Hold(*d.Record)
			}
			if code != registrar.CodeOK {
				return nil, (registrar.Result{Code: code}).Err()
			}
		}
		if next == 0 {
			break
		}
		if next <= cursor {
			return nil, ErrEvidence
		}
		cursor = next
	}
	if err := json.NewEncoder(hash).Encode([2]uint64{token.Applied, max(token.Applied, s.UnknownThrough)}); err != nil {
		return nil, err
	}
	historyBytes, err := json.Marshal(pin.history)
	if err != nil || len(historyBytes) > 512<<10 {
		return nil, registrar.ErrFull
	}
	s.History = sha256.Sum256(historyBytes)
	s.Audit = sha256.Sum256(audit)
	copy(s.Tail[:], hash.Sum(nil))
	b := committed.Encode()
	if len(b) > 9<<20 {
		return nil, registrar.ErrFull
	}
	s.Restrictions = sha256.Sum256(b)
	n.mu.Lock()
	defer n.mu.Unlock()
	n.local.mu.Lock()
	defer n.local.mu.Unlock()
	if token != n.cutLocked() {
		return nil, ErrChanged
	}
	for creator, res := range n.repair.reservations {
		if creator == who.node && res.Attempt == who.attempt {
			s.Floor = max(s.Floor, res.Floor)
		} else if res.Plan != [32]byte{} || res.Expires > time.Now().UnixMilli() {
			s.Floor = max(s.Floor, res.Epoch.N)
		}
	}
	answer := &probeImage{audit: audit, history: historyBytes, source: s, cut: token, image: image, held: b, owner: who.node, nonce: who.nonce, attempt: who.attempt, expires: time.Now().Add(2 * time.Minute)}
	n.repair.probe = answer
	return answer, nil
}

// A storage call can outlive cancellation. Keep its slot charged until the
// pinned reader actually finishes, even if a later round starts meanwhile.
func (n *Node) scanPage(ctx context.Context, scan func(uint64, int) ([]consensus.Entry, uint64, error), cursor uint64) ([]consensus.Entry, uint64, error) {
	type result struct {
		entries []consensus.Entry
		next    uint64
		err     error
	}
	n.mu.Lock()
	if n.repair.tailWorkers >= 4 {
		n.mu.Unlock()
		return nil, 0, consensus.ErrBusy
	}
	n.repair.tailWorkers++
	n.mu.Unlock()
	done := make(chan result, 1)
	go func() {
		entries, next, err := scan(cursor, 64)
		n.mu.Lock()
		n.repair.tailWorkers--
		n.mu.Unlock()
		done <- result{entries, next, err}
	}()
	select {
	case r := <-done:
		return r.entries, r.next, r.err
	case <-ctx.Done():
		return nil, 0, ctx.Err()
	}
}
