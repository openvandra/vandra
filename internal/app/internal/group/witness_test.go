package group

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/Bowl42/vandra/internal/app/internal/consensus"
	"github.com/Bowl42/vandra/internal/app/internal/consensus/raft"
)

// A Node run as a witness is a member only as one: it joins as nothing
// else, and a leader that has heard it gives it no other role.
func TestAWitnessNodeIsOnlyAWitness(t *testing.T) {
	n := newNet(t, nodeA)
	n.form(voter(nodeA))
	n.until(time.Minute, "it leads", func() bool { return n.ready() != nil })
	cfg := Config{Self: witness, Network: testNetwork, Witness: true, Dir: t.TempDir(), Store: &memStore{}, Transport: endpoint{n, witness}, Clock: n,
		Plugin: func(h consensus.Host) consensus.Plugin { return raft.New(h, raft.LAN) },
		Go:     func(f func()) { f() }}
	w, err := New(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	n.ids, n.nodes[witness], n.cfgs[witness] = append(n.ids, witness), w, cfg
	slices.Sort(n.ids)

	ep := n.nodes[nodeA].Status().Epoch
	if err := w.Join(ep, []consensus.Member{voter(nodeA), member(witness, consensus.Learner)}); !errors.Is(err, ErrWitnessRole) {
		t.Fatalf("a witness joined as a learner: %v", err)
	}
	if err := w.Join(ep, []consensus.Member{voter(nodeA), member(witness, consensus.Witness)}); err != nil {
		t.Fatal(err)
	}
	n.run(2 * time.Second)
	for _, r := range []consensus.Role{consensus.Voter, consensus.Learner} {
		if _, err := n.nodes[nodeA].ChangeMembers(consensus.Change{Node: witness, Role: r}); !errors.Is(err, ErrWitnessRole) {
			t.Fatalf("a witness Node added as a %v: %v", r, err)
		}
	}
	if _, err := n.nodes[nodeA].ChangeMembers(consensus.Change{Node: witness, Role: consensus.Witness}); err != nil {
		t.Fatalf("a witness Node added as a witness: %v", err)
	}
}
