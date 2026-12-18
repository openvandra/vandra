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
	c, err := n.nodes[nodeA].ChangeMembers(consensus.Change{Node: witness, Role: consensus.Witness})
	if err != nil {
		t.Fatalf("a witness Node added as a witness: %v", err)
	}
	for end := n.now + time.Minute; !isDone(c.Done()); n.step() {
		if n.now > end {
			t.Fatal("the witness was never added")
		}
		for _, id := range n.ids {
			for _, m := range n.nodes[id].Members() {
				if m.ID == witness && m.Role != consensus.Witness {
					t.Fatalf("Node %d applied the witness Node as a %v", id, m.Role)
				}
			}
		}
	}
	if c.Err() != nil || w.Stopped() {
		t.Fatalf("adding the witness: %v, witness stopped %v", c.Err(), w.Stopped())
	}
}

// A Node whose log gives it a vote, restarted as a witness, refuses to
// start: it never resumes a configuration in another role.
func TestAWitnessNeverResumesAnotherRole(t *testing.T) {
	n := newNet(t, nodeA)
	n.form(voter(nodeA))
	n.until(time.Minute, "it leads", func() bool { return n.ready() != nil })
	n.crash(nodeA)
	cfg := n.cfgs[nodeA]
	cfg.Witness = true
	node, err := New(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := node.Start(); !errors.Is(err, ErrWitnessRole) {
		t.Fatalf("a voter's log resumed under --witness: %v", err)
	}
}
