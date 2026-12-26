package group

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	"github.com/openvandra/vandra/internal/app/internal/consensus"
)

// wire lets the Nodes of ids recover with each other as their only peers.
// What they start runs from jobs.
func wire(w *net, jobs chan func(), ids ...uint64) {
	for _, id := range ids {
		n := w.nodes[id]
		n.cfg.LoadLocal = n.cfg.Store.(*memStore).LoadLocal
		n.cfg.Go = func(f func()) { jobs <- f }
		n.cfg.Peers = func() []uint64 {
			return slices.DeleteFunc(slices.Clone(ids), func(other uint64) bool { return other == id })
		}
		n.cfg.Exchange = func(ctx context.Context, to uint64, b []byte) ([]byte, error) {
			return w.nodes[to].RecoveryQuery(ctx, id, b)
		}
		n.publishApplied()
		w.cfgs[id] = n.cfg
	}
}

// drained runs what was started, then steps, until cond holds.
func drained(t *testing.T, w *net, jobs chan func(), what string, cond func() bool) {
	t.Helper()
	for range 1500 {
		for len(jobs) > 0 {
			(<-jobs)()
		}
		if cond() {
			return
		}
		w.step()
	}
	t.Fatal(what)
}

// led waits for a leader that takes changes.
func led(t *testing.T, w *net, jobs chan func()) {
	t.Helper()
	drained(t, w, jobs, "no settled leader", func() bool { l := w.ready(); return l != nil && !l.local.provisional })
}

// failSealed is a recovery of n's that fails once n and peer are sealed.
func failSealed(t *testing.T, w *net, n *Node, peer uint64) RecoveryPlan {
	t.Helper()
	peers := n.cfg.Peers
	n.cfg.Peers = func() []uint64 { return []uint64{peer} }
	defer func() { n.cfg.Peers = peers }()
	ctx := context.Background()
	p, err := n.PreviewRecovery(ctx, RecoveryRequest{Principal: "person", Op: nextOp(), Force: true})
	if err != nil {
		t.Fatal(err)
	}
	c, err := n.round(ctx, p)
	if err != nil || c.plan.Digest() != p.Digest() {
		t.Fatal("scenario", err)
	}
	if err = c.reserveMembers(ctx, n, "seal"); err != nil {
		t.Fatal(err)
	}
	n.abortAttempt(p)
	for _, id := range []uint64{n.cfg.Self, peer} {
		if r := w.nodes[id].repair.reservations[n.cfg.Self]; r.Plan != p.Digest() || r.Aborted {
			t.Fatal("scenario", r)
		}
	}
	return p
}

// Both sides of a partition recover to the same N. The higher side's
// attempt fails once sealed, and its Nodes adopt the lower side's epoch
// before the seals are taken back. The seals are above that epoch, so they
// are still closed, and nodeB can recover again.
func TestSealIsAbortedAfterASiblingOfItsNumberIsAdopted(t *testing.T) {
	w := threeMembers(t, true)
	w.crash(witness)
	w.partition(nodeA)
	jobs := make(chan func(), 64)
	won := recoverSide(t, w, nodeA, nodeB, jobs, false)
	a, b, c := w.nodes[nodeA], w.nodes[nodeB], w.nodes[laptop]
	drained(t, w, jobs, "nodeA never led its epoch", func() bool { return a.Ready() && !a.local.provisional })
	wire(w, jobs, nodeA, nodeB, laptop)
	lost := failSealed(t, w, b, laptop)
	if lost.Epoch.N != won.Plan.Epoch.N || !won.Plan.Epoch.Less(lost.Epoch) {
		t.Fatal("scenario", won.Plan.Epoch, lost.Epoch)
	}
	// laptop is asked only once it has adopted the epoch too.
	exchange := b.cfg.Exchange
	b.cfg.Exchange = func(ctx context.Context, to uint64, data []byte) ([]byte, error) {
		var q request
		if err := json.Unmarshal(data, &q); err != nil {
			return nil, err
		}
		if q.Kind == "abort" && to == laptop && c.m.Epoch != won.Plan.Epoch {
			return nil, ErrEvidence
		}
		return exchange(ctx, to, data)
	}
	w.heal()
	raw, err := json.Marshal(won)
	if err != nil {
		t.Fatal(err)
	}
	// nodeB is fenced before its next tick, and takes no seal back while it
	// is. nodeA offers laptop the epoch in its own time.
	b.Recv(nodeA, envelope(kindBootstrap, raw))
	for len(jobs) > 0 {
		(<-jobs)()
	}
	if b.repair.fence == nil || !b.repair.preparing.Aborting {
		t.Fatal("scenario: the epoch was not offered")
	}
	drained(t, w, jobs, "the epoch was not adopted, or the attempt not taken back", func() bool {
		for _, n := range []*Node{b, c} {
			if n.m.Epoch != won.Plan.Epoch || n.repair.fence != nil || n.local.provisional {
				return false
			}
		}
		return b.repair.preparing == nil && len(b.repair.abortQueue) == 0
	})
	for _, n := range []*Node{b, c} {
		if r := n.repair.reservations[nodeB]; r.Plan != lost.Digest() || !r.Aborted {
			t.Fatal("a seal outlived its attempt", n.cfg.Self, r)
		}
	}
	if _, err = b.PreviewRecovery(context.Background(), RecoveryRequest{Principal: "person", Op: nextOp(), Force: true}); err != nil {
		t.Fatal("cannot recover again", err)
	}
}

// A sealed Node joins again and is told of the abort before its snapshot
// arrives. The seal is closed all the same.
func TestSealIsAbortedWhileJoining(t *testing.T) {
	w := threeMembers(t, true)
	jobs := make(chan func(), 64)
	wire(w, jobs, nodeA, laptop)
	a, c := w.nodes[nodeA], w.nodes[laptop]
	p := failSealed(t, w, a, laptop)
	if err := c.Join(a.m.Epoch, a.Members()); err != nil {
		t.Fatal(err)
	}
	drained(t, w, jobs, "the attempt was not taken back", func() bool {
		return a.repair.preparing == nil && len(a.repair.abortQueue) == 0
	})
	if c.m != nil {
		t.Fatal("scenario: the snapshot arrived first")
	}
	led(t, w, jobs)
	w.changed(consensus.Change{Node: laptop, Remove: true})
	led(t, w, jobs)
	w.changed(consensus.Change{Node: laptop, Role: consensus.Learner})
	drained(t, w, jobs, "laptop never joined", func() bool { return c.m != nil && c.join == nil })
	w.crash(laptop)
	w.restart(laptop)
	if r := w.nodes[laptop].repair.reservations[nodeA]; r.Plan != p.Digest() || !r.Aborted {
		t.Fatal("a seal outlived its attempt", r)
	}
}

// laptop seals an epoch, is removed from it, joins it again and installs it
// from a snapshot. Its seal is behind it by then, and does not refuse the
// next recovery of the Node that asked for it.
func TestAConsumedSealAdmitsTheNextAttempt(t *testing.T) {
	w, jobs, d := sealedGroup(t)
	removeSealed(t, w, jobs)
	a, c := w.nodes[nodeA], w.nodes[laptop]
	w.heal()
	if err := c.Join(d.Plan.Epoch, append(a.Members(), member(laptop, consensus.Learner))); err != nil {
		t.Fatal(err)
	}
	led(t, w, jobs)
	w.changed(consensus.Change{Node: laptop, Role: consensus.Learner})
	drained(t, w, jobs, "laptop never joined", func() bool {
		return c.m != nil && c.join == nil && !c.local.provisional && !a.local.provisional
	})
	if r := c.repair.reservations[nodeA]; c.m.Epoch != d.Plan.Epoch || r.Plan != d.Plan.Digest() || r.Aborted {
		t.Fatal("scenario", c.m.Epoch, r)
	}
	p, err := a.PreviewRecovery(context.Background(), RecoveryRequest{Principal: "owner", Op: nextOp(), Force: true})
	if err != nil {
		t.Fatal("a consumed seal refused the next attempt", err)
	}
	if r := c.repair.reservations[nodeA]; r.Attempt != p.Attempt || r.Serial != p.Serial || r.Epoch != p.Epoch {
		t.Fatal("the new attempt holds no reservation", r)
	}
}
