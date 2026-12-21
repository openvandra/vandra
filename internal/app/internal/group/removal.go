package group

import (
	"context"
	"encoding/json"
	"slices"
	"time"

	"github.com/Bowl42/vandra/internal/app/internal/consensus"
	"github.com/Bowl42/vandra/internal/app/internal/registrar"
)

// Status discloses no document. Only a read against the current quorum
// can retire an identity which still has a valid creation seal.
func (n *Node) removalStatus(ctx context.Context, from uint64, q request) (reply, error) {
	n.mu.Lock()
	d := n.repair.installed
	s := n.cons.Status()
	if n.m == nil {
		n.mu.Unlock()
		return reply{}, ErrEvidence
	}
	invite, known := n.m.Invitation(from)
	eligible := d != nil && known && invite.Removed != (registrar.Revision{}) && invite.Raft == q.Reservation.Raft && d.Plan.Digest() == q.Reservation.Plan && !n.local.provisional && !s.Joint && n.member()
	n.mu.Unlock()
	if !eligible {
		return reply{}, ErrEvidence
	}
	if _, err := n.GetLinear(ctx, "recovery"); err != nil {
		return reply{}, err
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	now := n.cons.Status()
	if n.repair.installed != d || n.local.provisional || now.Epoch != s.Epoch || now.Term != s.Term || now.Conf != s.Conf || now.Joint || !n.member() {
		return reply{}, ErrChanged
	}
	return reply{Plan: q.Reservation.Plan, Raft: q.Reservation.Raft, Source: Survivor{Epoch: s.Epoch, Conf: s.Conf, Members: n.cons.Members()}}, nil
}

func (n *Node) checkRemoval(d *decision) {
	if n.repair.checking || n.repair.busy || n.cfg.Exchange == nil || d.Added != nil || len(d.Plan.Members) < 2 {
		return
	}
	run := n.incarnation
	self := n.cfg.Self
	q := request{Kind: "removed", Nonce: newIncarnation(), Reservation: reservation{Plan: d.Plan.Digest(), Raft: n.cons.Status().Raft}}
	voters := slices.DeleteFunc(slices.Clone(d.Plan.Members), func(m consensus.Member) bool { return !m.Role.Votes() })
	n.repair.checking = true
	n.cfg.Go(func() {
		defer func() { n.mu.Lock(); n.repair.checking = false; n.mu.Unlock() }()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		counts := map[[32]byte]int{}
		for _, m := range voters {
			if m.ID == self {
				continue
			}
			r, err := n.call(ctx, m.ID, q)
			if err != nil || r.Plan != q.Reservation.Plan || r.Raft != q.Reservation.Raft || r.Source.Epoch != d.Plan.Epoch || Validate(r.Source.Members) != nil || slices.ContainsFunc(r.Source.Members, func(member consensus.Member) bool { return member.Raft == r.Raft }) {
				continue
			}
			key := digest(r.Source)
			counts[key]++
			if counts[key]*2 <= len(voters) {
				continue
			}
			n.mu.Lock()
			if n.incarnation == run && n.repair.installed == d && n.local.provisional && n.repair.fence == nil {
				next := *d
				next.Removed = true
				next.Left = nil
				if err := n.persistDecision(next); err != nil {
					n.fail(err)
				} else {
					n.cons.Stop()
				}
			}
			n.mu.Unlock()
			return
		}
	})
}

func (n *Node) retired() bool { return n.repair.installed != nil && n.repair.installed.Removed }

// An excluded sealed voter may never obtain the bootstrap image. Quorum
// removal evidence retires that invitation while its old WAL stays pinned.
func (n *Node) checkPendingRemoval(parent context.Context, a *adoption, raft uint64) {
	ctx, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()
	q := request{Kind: "removed", Nonce: newIncarnation(), Reservation: reservation{Plan: a.Plan, Raft: raft}}
	voters := slices.DeleteFunc(slices.Clone(a.Pending.Plan.Members), func(m consensus.Member) bool { return !m.Role.Votes() })
	counts := map[[32]byte]int{}
	for _, v := range voters {
		if v.ID == n.cfg.Self {
			continue
		}
		short, stop := context.WithTimeout(ctx, time.Second)
		r, err := n.call(short, v.ID, q)
		stop()
		if err != nil || r.Plan != a.Plan || r.Raft != raft || r.Source.Epoch != a.Epoch || Validate(r.Source.Members) != nil || slices.ContainsFunc(r.Source.Members, func(m consensus.Member) bool { return m.Raft == raft }) {
			continue
		}
		h := digest(r.Source)
		counts[h]++
		if 2*counts[h] <= len(voters) {
			continue
		}
		next := *a
		next.Removed = true
		b, err := json.Marshal(next)
		if err != nil {
			return
		}
		n.mu.Lock()
		defer n.mu.Unlock()
		if n.repair.fence != a {
			return
		}
		if err = n.cfg.Store.Update(ctx, func(tx registrar.Tx) error { return tx.Put(LocalCollection, "adoption", b) }); err != nil {
			n.fail(err)
			return
		}
		n.repair.fence = &next
		return
	}
}
