package group

import (
	"context"
	"errors"
	"testing"

	"github.com/Bowl42/vandra/internal/app/internal/consensus"
)

// A voter heard only through its recovery queries may be fenced, so it does
// not make the majority a membership change needs.
func TestRecoveryQueryIsNotReachabilityForAChange(t *testing.T) {
	w := newNet(t, nodeA, nodeB, laptop)
	w.form(voter(nodeA), voter(nodeB), voter(laptop))
	n := w.nodes[nodeA]
	n.cfg.LoadLocal = n.cfg.Store.Load
	n.cfg.Peers = func() []uint64 { return []uint64{nodeB, laptop} }
	add := consensus.Change{Node: 5, Raft: 5, Role: consensus.Learner}
	_, _ = n.RecoveryQuery(context.Background(), nodeB, []byte("{}"))
	if !n.heardSince(nodeB, w.now) {
		t.Fatal("the query was not noted")
	}
	if _, err := n.ChangeMembers(add); !errors.Is(err, ErrNoMajority) {
		t.Fatal("counted a voter that only sent a recovery query", err)
	}
	n.Recv(nodeB, envelope(kindInstalled, nil))
	if _, err := n.ChangeMembers(add); !errors.Is(err, consensus.ErrNotLeader) {
		t.Fatal("did not count a voter heard from in the group", err)
	}
}
