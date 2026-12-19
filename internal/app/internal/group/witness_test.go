package group

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/Bowl42/vandra/internal/app/internal/consensus"
	"github.com/Bowl42/vandra/internal/app/internal/consensus/raft"
)

// A Node run as a witness is a member only as one: it joins as nothing
// else, a leader that has heard it gives it no other role a person asks
// for, and it is never a voter, only a learner while it is staged.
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
				if m.ID == witness && m.Role == consensus.Voter {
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

// A witness added past a snapshot, where the joint configuration needs
// its vote, catches up from a snapshot that names it and the group leaves
// the joint configuration: from a sole voter, with a learner in the same
// change, and from three voters to one and the witness.
func TestAWitnessAddedPastASnapshotCatchesUp(t *testing.T) {
	for _, tc := range []struct {
		name   string
		voters []uint64
		change []consensus.Change
		after  []consensus.Member
	}{
		{"sole voter", []uint64{nodeA},
			[]consensus.Change{{Node: witness, Role: consensus.Witness}, {Node: laptop, Role: consensus.Learner}},
			[]consensus.Member{voter(nodeA), member(witness, consensus.Witness), member(laptop, consensus.Learner)}},
		{"three voters", []uint64{nodeA, nodeB, laptop},
			[]consensus.Change{{Node: witness, Role: consensus.Witness}, {Node: nodeB, Remove: true}, {Node: laptop, Remove: true}},
			[]consensus.Member{voter(nodeA), member(witness, consensus.Witness)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n := newNet(t, nodeA, nodeB, laptop)
			for _, id := range n.ids {
				n.cfgs[id] = withSnapEvery(n.cfgs[id], 4)
				n.nodes[id].cfg.SnapEvery = 4
			}
			var ms []consensus.Member
			for _, id := range tc.voters {
				ms = append(ms, voter(id))
			}
			n.form(ms...)
			n.until(time.Minute, "it leads", func() bool { return n.ready() != nil })
			n.lead(nodeA)
			for i := range 12 {
				n.mustPut(nodeA, fmt.Sprint("k", i), "v")
			}
			cfg := Config{Self: witness, Network: testNetwork, Witness: true, Dir: t.TempDir(), Store: &memStore{}, Transport: endpoint{n, witness}, Clock: n,
				Plugin: func(h consensus.Host) consensus.Plugin { return raft.New(h, raft.LAN) },
				Go:     func(f func()) { f() }, SnapEvery: 4}
			w, err := New(context.Background(), cfg)
			if err != nil {
				t.Fatal(err)
			}
			n.ids, n.nodes[witness], n.cfgs[witness] = append(n.ids, witness), w, cfg
			slices.Sort(n.ids)
			joining := []uint64{witness}
			if len(tc.voters) == 1 {
				joining = append(joining, laptop)
			}
			for _, id := range joining {
				if err := n.nodes[id].Join(n.nodes[nodeA].Status().Epoch, tc.after); err != nil {
					t.Fatal(err)
				}
			}
			n.run(2 * time.Second)
			n.changed(tc.change...)
			n.mustPut(nodeA, "after", "v")
			n.until(time.Minute, "the witness applies the write", func() bool { return n.nodes[witness].Applied() >= n.nodes[nodeA].Applied() })
		})
	}
}
