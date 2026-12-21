package group

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/Bowl42/vandra/internal/app/internal/consensus"
	"github.com/Bowl42/vandra/internal/app/internal/registrar"
)

type candidate struct {
	plan  RecoveryPlan
	image []byte
	cut   cut
	nonce string
}

func (n *Node) ownRound() error {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.repair.busy {
		return consensus.ErrBusy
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
	seed := RecoveryPlan{RecoveryRequest: req, Network: n.cfg.Network, Attempt: newIncarnation(), Public: pub}
	c, err := n.round(ctx, seed)
	if err != nil {
		return RecoveryPlan{}, err
	}
	n.mu.Lock()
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
	c := candidate{nonce: newIncarnation()}
	p := &c.plan
	p.RecoveryRequest, p.Network, p.Attempt, p.Public = seed.RecoveryRequest, seed.Network, seed.Attempt, seed.Public
	p.Missing = map[uint64]int64{}
	peers := append(slices.Clone(n.cfg.Peers()), n.cfg.Self)
	slices.Sort(peers)
	if len(peers) > maxPeers || peers[0] == 0 || len(slices.Compact(slices.Clone(peers))) != len(peers) {
		return c, ErrEvidence
	}
	var held registrar.Restrictions
	for _, id := range peers {
		probe, stop := context.WithTimeout(ctx, 3*time.Second)
		r, err := n.call(probe, id, request{Nonce: c.nonce, Kind: "probe"})
		timedOut := errors.Is(probe.Err(), context.DeadlineExceeded)
		stop()
		if err != nil {
			if ctx.Err() != nil {
				return c, ctx.Err()
			}
			if !timedOut || id == n.cfg.Self || errors.Is(err, ErrEvidence) {
				return c, err
			}
			n.mu.Lock()
			t, heard := n.heard[id]
			now := n.cfg.Clock.Now()
			n.mu.Unlock()
			if heard && now-t < heardWithin {
				return c, ErrEvidence
			}
			p.Missing[id] = t.Milliseconds()
			continue
		}
		if r.Source.Node != id {
			return c, ErrEvidence
		}
		p.Survivors = append(p.Survivors, r.Source)
		if r.Source.Nonmember {
			continue
		}
		b, err := n.pages(ctx, id, request{Kind: "held", Nonce: c.nonce}, r.Source.Restrictions, 9<<20)
		if err != nil {
			return c, err
		}
		var h registrar.Restrictions
		if json.Unmarshal(b, &h) != nil {
			return c, ErrEvidence
		}
		if code := held.Merge(h); code != registrar.CodeOK {
			return c, (registrar.Result{Code: code}).Err()
		}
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
	if err = m.FoldRestrictions(held); err != nil {
		return c, err
	}
	if err = c.reserveMembers(ctx, n, "reserve"); err != nil {
		return c, err
	}
	if err = p.validate(); err != nil {
		return c, err
	}
	if err = m.Recover(p.Epoch, p.Digest()); err != nil {
		return c, err
	}
	c.image = m.Encode()
	if len(c.image) > 16<<20 {
		return c, registrar.ErrFull
	}
	p.Image = sha256.Sum256(c.image)
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.repair.probe == nil || n.repair.probe.nonce != c.nonce {
		return c, ErrChanged
	}
	c.cut = n.repair.probe.cut
	return c, ctx.Err()
}

func (c *candidate) reserveMembers(ctx context.Context, n *Node, kind string) error {
	p := &c.plan
	for i, m := range p.Members {
		r := reservation{Attempt: p.Attempt, Epoch: p.Epoch, Key: p.Public}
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
		p.Members[i].Raft = out.Raft
	}
	return nil
}
