package group

import (
	"context"
	"testing"

	"github.com/openvandra/vandra/internal/app/internal/registrar"
)

// A fence outlives a restart without a roster to ask: it is kept, and
// nothing is asked.
func TestFenceKeptWithoutARoster(t *testing.T) {
	_, _, d := sealedGroup(t)
	const x = 7
	w := newNet(t, nodeA, nodeB, x)
	w.form(voter(nodeA), voter(nodeB), voter(x))
	n := w.nodes[x]
	n.cfg.LoadLocal = n.cfg.Store.(*memStore).LoadLocal
	n.publishApplied()
	a, err := n.fenceFor(context.Background(), d, n.incarnation, n.cfg.RosterVersion())
	if err != nil || a.Manual {
		t.Fatal(err, a)
	}
	n.Stop()
	cfg := n.cfg
	cfg.Peers, cfg.RosterVersion = nil, nil
	cfg.Exchange = func(context.Context, uint64, []byte) ([]byte, error) {
		t.Error("asked a Node without a roster")
		return nil, ErrEvidence
	}
	restored, err := New(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	for range gossipEvery {
		restored.Tick()
	}
	if f := restored.repair.fence; f == nil || f.Raft != a.Raft {
		t.Fatal("lost the fence", f)
	}
}

// endingStore ends the caller's round as a transaction starts, and gives
// the transaction up if its own context ended with it.
type endingStore struct {
	Store
	end     context.CancelFunc
	bounded bool
}

func (s *endingStore) Update(ctx context.Context, fn func(registrar.Tx) error) error {
	s.end()
	_, s.bounded = ctx.Deadline()
	if err := ctx.Err(); err != nil {
		return err
	}
	return s.Store.Update(ctx, fn)
}

// A round that ends while its fence is saved leaves the fence saved, not
// local authorization closed over an unknown outcome.
func TestFenceWriteOutlastsItsRound(t *testing.T) {
	_, _, d := sealedGroup(t)
	const x = 7
	w := newNet(t, nodeA, nodeB, x)
	w.form(voter(nodeA), voter(nodeB), voter(x))
	n := w.nodes[x]
	n.cfg.LoadLocal = n.cfg.Store.(*memStore).LoadLocal
	n.publishApplied()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	store := &endingStore{Store: n.cfg.Store, end: cancel}
	n.cfg.Store = store
	if _, err := n.fenceFor(ctx, d, n.incarnation, n.cfg.RosterVersion()); err != nil || n.repair.fence == nil || n.local.uncertain {
		t.Fatal("the round's end reached its fence", err, n.local.uncertain)
	}
	if !store.bounded {
		t.Fatal("the fence's write has no bound")
	}
}
