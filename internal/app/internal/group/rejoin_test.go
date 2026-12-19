package group

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Bowl42/vandra/internal/app/internal/consensus"
)

// joined makes id a learner of the group nodeA formed alone.
func (n *net) joined(id uint64) consensus.Epoch {
	n.t.Helper()
	e := n.nodes[nodeA].Status().Epoch
	if err := n.nodes[id].Join(e, []consensus.Member{voter(nodeA), member(id, consensus.Learner)}); err != nil {
		n.t.Fatal(err)
	}
	n.run(2 * time.Second)
	n.changed(consensus.Change{Node: id, Role: consensus.Learner})
	n.until(time.Minute, "it is a member", func() bool { return n.nodes[id].Member() })
	return e
}

// A Node that left a group for another never joins the first again: what
// it held there went with the log it formatted for the second.
func TestANodeDoesNotJoinAGroupItLeftAgain(t *testing.T) {
	n := newNet(t, nodeA, nodeB, laptop)
	n.form(voter(nodeA))
	n.until(time.Minute, "it leads", func() bool { return n.ready() != nil })
	e := n.joined(nodeB)
	f := consensus.Epoch{N: 1, Node: laptop}
	if err := n.nodes[laptop].Form(context.Background(), f, []consensus.Member{voter(laptop)}); err != nil {
		t.Fatal(err)
	}
	if err := n.nodes[nodeB].Join(f, []consensus.Member{voter(laptop), member(nodeB, consensus.Learner)}); err != nil {
		t.Fatal(err)
	}
	err := n.nodes[nodeB].Join(e, []consensus.Member{voter(nodeA), member(nodeB, consensus.Learner)})
	if !errors.Is(err, consensus.ErrRemoved) {
		t.Fatalf("joined the group it left again: %v", err)
	}
}

// A Node removed from a group is never admitted again under its id, even
// after it lost everything it held and joins as new.
func TestARemovedNodeIsNotAdmittedAgain(t *testing.T) {
	n := newNet(t, nodeA, nodeB)
	n.form(voter(nodeA))
	n.until(time.Minute, "it leads", func() bool { return n.ready() != nil })
	e := n.joined(nodeB)
	n.changed(consensus.Change{Node: nodeB, Remove: true})
	n.wipe(nodeB)
	if err := n.nodes[nodeB].Join(e, []consensus.Member{voter(nodeA), member(nodeB, consensus.Learner)}); err != nil {
		t.Fatal(err)
	}
	a := n.nodes[nodeA]
	if _, err := a.ChangeMembers(consensus.Change{Node: nodeB, Role: consensus.Learner}); !errors.Is(err, consensus.ErrRemoved) {
		t.Fatalf("the leader took a removed Node back: %v", err)
	}
	// The plugin refuses it too, whatever its kernel asks.
	if err := a.cons.Change([]consensus.Change{{Node: nodeB, Role: consensus.Learner}}); !errors.Is(err, consensus.ErrRemoved) {
		t.Fatalf("the plugin took a removed Node back: %v", err)
	}
	n.run(10 * time.Second)
	if n.nodes[nodeB].Member() || len(a.Members()) != 1 {
		t.Fatalf("a removed Node is back: members %v", a.Members())
	}
}
