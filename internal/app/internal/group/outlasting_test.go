package group

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app/internal/consensus"
)

// A request that ends while its epoch is committed leaves the epoch
// installed, not the Node stopped.
func TestStageCommitOutlastsItsRequest(t *testing.T) {
	w := newNet(t, nodeA)
	w.form(voter(nodeA))
	n := w.nodes[nodeA]
	n.cfg.LoadLocal = n.cfg.Store.(*memStore).LoadLocal
	n.cfg.Peers = func() []uint64 { return nil }
	n.cfg.Exchange = func(context.Context, uint64, []byte) ([]byte, error) { return nil, ErrEvidence }
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	p, err := n.PreviewRecovery(ctx, RecoveryRequest{Principal: "person", Op: "outlast", Force: true})
	if err != nil {
		t.Fatal(err)
	}
	c, err := n.round(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	if err = c.reserveMembers(ctx, n, "seal"); err != nil {
		t.Fatal(err)
	}
	h := p.Digest()
	d := decision{Plan: p, Signature: ed25519.Sign(n.repair.key, h[:])}
	store := &endingStore{Store: n.cfg.Store, end: cancel}
	n.cfg.Store = store
	if err = n.stage(ctx, d, c.image, c.cut, c.audit, &c); err != nil || n.Stopped() || n.m.Epoch != p.Epoch {
		t.Fatal("the request's end reached its commit", err, n.Stopped())
	}
	if !store.bounded {
		t.Fatal("the commit has no bound")
	}
}

// A round that ends while a removal is saved leaves the removal saved, not
// the Node stopped.
func TestRemovalWriteOutlastsItsRound(t *testing.T) {
	_, _, d := sealedGroup(t)
	n, a := fencedLearner(t, d)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	n.cfg.Peers = func() []uint64 { return []uint64{nodeB} }
	n.cfg.Exchange = func(_ context.Context, _ uint64, b []byte) ([]byte, error) {
		var q request
		if err := json.Unmarshal(b, &q); err != nil {
			return nil, err
		}
		return json.Marshal(reply{Nonce: q.Nonce, Plan: q.Reservation.Plan, Raft: q.Reservation.Raft, Source: Survivor{Epoch: d.Plan.Epoch, Conf: 9, Members: []consensus.Member{voter(nodeB)}}})
	}
	store := &endingStore{Store: n.cfg.Store, end: cancel}
	n.cfg.Store = store
	n.checkPendingRemoval(ctx, a, a.Raft)
	if n.Stopped() || !n.repair.fence.Removed || !store.bounded {
		t.Fatal("the round's end reached the removal", n.Stopped(), n.repair.fence.Removed, store.bounded)
	}
}

// overdue is a context past its deadline whose timer has yet to run.
type overdue struct{ context.Context }

func (overdue) Deadline() (time.Time, bool) { return time.Now().Add(-time.Millisecond), true }

// What cannot be taken back is not begun past the deadline, though the
// context does not say yet that it is over.
func TestNothingFinalBeginsPastItsDeadline(t *testing.T) {
	late := overdue{context.Background()}
	_, _, d := sealedGroup(t)

	n, a := fencedLearner(t, d)
	n.cfg.Peers = func() []uint64 { return []uint64{nodeB} }
	n.cfg.Exchange = func(_ context.Context, _ uint64, b []byte) ([]byte, error) {
		var q request
		if err := json.Unmarshal(b, &q); err != nil {
			return nil, err
		}
		return json.Marshal(reply{Nonce: q.Nonce, Plan: q.Reservation.Plan, Raft: q.Reservation.Raft, Source: Survivor{Epoch: d.Plan.Epoch, Conf: 9, Members: []consensus.Member{voter(nodeB)}}})
	}
	if _, removed := n.removalQuorum(late, a.Pending.Plan, a.Raft, nil); !removed {
		t.Fatal("scenario: no proof of the removal")
	}
	n.checkPendingRemoval(late, a, a.Raft)
	if n.repair.fence.Removed {
		t.Error("retired past the deadline")
	}

	n.repair.fence = nil
	if _, err := n.fenceFor(late, d, n.incarnation, n.cfg.RosterVersion()); !errors.Is(err, context.DeadlineExceeded) || n.repair.fence != nil {
		t.Error("fenced past the deadline", err)
	}

	w := newNet(t, nodeA)
	w.form(voter(nodeA))
	n = w.nodes[nodeA]
	n.cfg.LoadLocal = n.cfg.Store.(*memStore).LoadLocal
	n.cfg.Peers = func() []uint64 { return nil }
	n.cfg.Exchange = func(context.Context, uint64, []byte) ([]byte, error) { return nil, ErrEvidence }
	p, err := n.PreviewRecovery(context.Background(), RecoveryRequest{Principal: "person", Op: "late", Force: true})
	if err != nil {
		t.Fatal(err)
	}
	c, err := n.round(context.Background(), p)
	if err != nil {
		t.Fatal(err)
	}
	if err = c.reserveMembers(context.Background(), n, "seal"); err != nil {
		t.Fatal(err)
	}
	h, old := p.Digest(), n.m.Epoch
	signed := decision{Plan: p, Signature: ed25519.Sign(n.repair.key, h[:])}
	if err = n.stage(late, signed, c.image, c.cut, c.audit, &c); !errors.Is(err, context.DeadlineExceeded) || n.m.Epoch != old {
		t.Error("installed past the deadline", err, n.m.Epoch)
	}
}
