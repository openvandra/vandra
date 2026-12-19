package group

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Bowl42/vandra/internal/app/internal/consensus"
)

// wipe restarts id with nothing: an empty directory and store.
func (n *net) wipe(id uint64) {
	n.t.Helper()
	n.crash(id)
	cfg := n.cfgs[id]
	cfg.Dir, cfg.Store = n.t.TempDir(), &memStore{}
	node, err := New(context.Background(), cfg)
	if err != nil {
		n.t.Fatal(err)
	}
	n.cfgs[id], n.nodes[id] = cfg, node
	delete(n.down, id)
}

// A voter that lost its data directory and joins under its id again is
// told it votes by the leader's snapshot: it stops there and votes for no
// one, so the witness alone elects no leader once the other voter is gone.
func TestAVoterThatLostItsStateDoesNotVote(t *testing.T) {
	n := newNet(t, nodeA, nodeB, witness)
	for _, id := range n.ids {
		n.cfgs[id] = withSnapEvery(n.cfgs[id], 8)
		n.nodes[id].cfg.SnapEvery = 8
	}
	n.form(voter(nodeA), voter(nodeB), member(witness, consensus.Witness))
	n.until(time.Minute, "it leads", func() bool { return n.ready() != nil })
	n.lead(nodeA)
	for range 12 {
		n.mustPut(nodeA, "k", "v")
	}
	e, members := n.nodes[nodeA].Status().Epoch, n.nodes[nodeA].Members()
	n.wipe(nodeB)
	if err := n.nodes[nodeB].Join(e, members); err != nil {
		t.Fatal(err)
	}
	n.run(10 * time.Second)
	n.crash(nodeA)
	n.run(30 * time.Second)
	if l := n.ready(); l != nil {
		t.Fatalf("Node %d leads with the vote of a voter that lost its state", l.cfg.Self)
	}
	if !n.nodes[nodeB].Stopped() {
		t.Fatal("a voter that lost its state did not stop")
	}
}

// A member whose log is gone while its store is not refuses to start.
func TestAMemberWithoutItsLogDoesNotStart(t *testing.T) {
	n := threeMembers(t, false)
	n.mustPut(n.ready().cfg.Self, "k", "v")
	n.crash(nodeB)
	wals, err := filepath.Glob(filepath.Join(n.cfgs[nodeB].Dir, "*.wal"))
	if err != nil || len(wals) == 0 {
		t.Fatalf("no log to lose: %v", err)
	}
	for _, w := range wals {
		if err := os.Remove(w); err != nil {
			t.Fatal(err)
		}
	}
	node, err := New(context.Background(), n.cfgs[nodeB])
	if err != nil {
		t.Fatal(err)
	}
	if err := node.Start(); !errors.Is(err, consensus.ErrLostState) {
		t.Fatalf("started without its log: %v", err)
	}
}
