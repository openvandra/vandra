package group

import (
	"context"
	"testing"
)

// A fence outlives a restart without a roster to ask: it is kept, and
// nothing is asked.
func TestFenceKeptWithoutARoster(t *testing.T) {
	_, _, d := sealedGroup(t)
	const x = 7
	w := newNet(t, nodeA, nodeB, x)
	w.form(voter(nodeA), voter(nodeB), voter(x))
	n := w.nodes[x]
	n.cfg.LoadLocal = n.cfg.Store.Load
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
