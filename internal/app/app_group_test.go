package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/consensus"
	consgroup "github.com/openvandra/vandra/internal/app/internal/group"
	"github.com/openvandra/vandra/internal/app/internal/groupnet"
	"github.com/openvandra/vandra/internal/app/internal/registrar"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// Two Nodes of a Network carry the group's messages over keywire: a write
// on the voter reaches the learner, and each Node's row says where it
// stands.
func TestGroupRunsBetweenNodesOverKeywire(t *testing.T) {
	was := fixtureLife
	fixtureLife = time.Minute
	t.Cleanup(func() { fixtureLife = was })
	one, two, oneNodes, twoNodes := newNodeFixtures(t, func(a *App) { a.Consensus = t.TempDir() })
	for _, f := range []*fixture{one, two} {
		f.eventually("the group is loaded", func() bool { return f.app.group.node.Load() != nil })
	}
	g1, g2 := one.app.group.node.Load(), two.app.group.node.Load()
	if g1.Member() || g2.Member() {
		t.Fatal("a Node with another in its Network formed a group of its own")
	}
	oneID, twoID := consensusID(oneNodes.self), consensusID(twoNodes.self)
	ep := consensus.Epoch{N: 1, Node: oneID}
	oneRaft, err := g1.FormRaftID()
	if err != nil {
		t.Fatal(err)
	}
	members := []consensus.Member{{ID: oneID, Raft: oneRaft, Role: consensus.Voter}, {ID: twoID, Raft: twoID, Role: consensus.Learner}}
	if err := g2.Join(ep, members); err != nil {
		t.Fatal(err)
	}
	// The group is formed with the joiner under the raft id its join
	// drew.
	members[1].Raft = g2.Status().Raft
	if err := g1.Form(context.Background(), ep, members); err != nil {
		t.Fatal(err)
	}
	// Elections take 6–10 s on the timing for Nodes behind a relay.
	for deadline := time.Now().Add(30 * time.Second); !g1.Ready(); time.Sleep(50 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the voter never led")
		}
	}
	if _, err := g1.Commit(context.Background(), registrar.Command{Kind: registrar.KindPut, Key: "k", Value: []byte("v")}); err != nil {
		t.Fatal(err)
	}
	two.eventually("the learner applies the write", func() bool {
		e, _ := g2.Get(context.Background(), "k")
		return string(e.Value) == "v"
	})
	// A batch at its bound crosses; one past it is refused unread.
	big := append([]byte{0xff}, make([]byte, groupnet.MaxMessage-1)...)
	if err := one.app.deliverConsensus(context.Background(), twoID, [][]byte{big}); err != nil {
		t.Fatalf("a batch at its bound: %v", err)
	}
	if err := one.app.deliverConsensus(context.Background(), twoID, [][]byte{big, big}); err == nil {
		t.Fatal("a batch past its bound was taken")
	}
	// Only the consensus batch is that large: any other query keeps the
	// ordinary bound.
	cl, err := one.app.Nodes.Client(context.Background(), twoNodes.self)
	if err != nil {
		t.Fatal(err)
	}
	var f *state.Failure
	if _, err := cl.Query(context.Background(), sharedRelaysQuery, make([]byte, ordinaryQueryArgs+1)); !errors.As(err, &f) || f.Code != "too_large" {
		t.Fatalf("an ordinary query past its bound: %v", err)
	}
	two.eventually("the learner's row says it follows the voter", func() bool {
		b, ok := two.rows(consensusName)["status"]
		st := &apppb.ConsensusStatus{}
		return ok && proto.Unmarshal(b, st) == nil && st.GetRole() == "learner" && st.GetLeader() == oneID
	})
}

// loneNode is the only Node of its Network.
type loneNode struct{}

func (loneNode) Self() (keywire.NetworkID, keywire.NodeID) {
	return keywire.NetworkID{1}, keywire.NodeID{1}
}
func (loneNode) SelfName() string      { return "lone" }
func (loneNode) Others() []NodeInfo    { return nil }
func (loneNode) Alone() bool           { return true }
func (loneNode) RosterVersion() uint64 { return 0 }
func (loneNode) Client(context.Context, keywire.NodeID) (*state.Client, error) {
	return nil, errors.New("no other Node")
}

// A Node alone in its Network forms no group of itself: a person forms
// it.
func TestALoneNodeFormsNoGroupOfItself(t *testing.T) {
	f, _ := newMessagingFixture(t, func(a *App) { a.Nodes, a.Consensus = loneNode{}, t.TempDir() })
	f.eventually("the group is loaded", func() bool { return f.app.group.node.Load() != nil })
	if g := f.app.group.node.Load(); g.Member() || g.Fresh() {
		t.Fatal("a lone Node formed a group without a person")
	}
}

// unnamedNode is a Node its roster gives no id, as while another Node
// claims the same one.
type unnamedNode struct{ loneNode }

func (unnamedNode) Self() (keywire.NetworkID, keywire.NodeID) {
	return keywire.NetworkID{1}, keywire.NodeID{}
}
func (unnamedNode) Alone() bool { return false }

// A Node without an id starts as long as it was never in a group; one that
// holds a group's state cannot apply its restrictions, and does not.
func TestANodeWithoutAnIDStartsOnlyOutsideAGroup(t *testing.T) {
	dir := t.TempDir()
	f, _ := newMessagingFixture(t, func(a *App) { a.Nodes, a.Consensus = loneNode{}, dir })
	f.eventually("plugins are loaded", func() bool { return f.app.plugins.Load() != nil })
	f.stop()

	again := New(f.offered)
	again.Nodes, again.Consensus = unnamedNode{}, dir
	openState(again, f.store)
	if err := again.startGroup(f.ctx); err != nil {
		t.Fatalf("a Node that was in no group did not start: %v", err)
	}
	if again.group.node.Load() != nil {
		t.Fatal("a Node without an id runs a group")
	}

	if err := (groupStore{again}).Update(f.ctx, func(tx registrar.Tx) error {
		return tx.Put(consgroup.LocalCollection, "adoption", []byte("{}"))
	}); err != nil {
		t.Fatal(err)
	}
	if err := again.startGroup(f.ctx); err == nil || !strings.Contains(err.Error(), consgroup.LocalCollection) {
		t.Fatalf("a Node holding a group's state started without the group: %v", err)
	}
}

// countingNodes counts the times the other Node is asked for.
type countingNodes struct {
	manyNodes
	asked *atomic.Int32
}

func (n countingNodes) Client(ctx context.Context, id keywire.NodeID) (*state.Client, error) {
	n.asked.Add(1)
	return n.manyNodes.Client(ctx, id)
}

// A message can reach the group while Run ends and after: what Run waited
// for has ended, and the group starts nothing more.
func TestTheGroupStartsNoWorkOnceRunEnds(t *testing.T) {
	var asked atomic.Int32
	self, other := nodeID(1, 0), nodeID(2, 0)
	a := New()
	a.Nodes, a.Consensus = countingNodes{manyNodes{self: self, others: []NodeInfo{{ID: other}}}, &asked}, t.TempDir()
	openState(a, memStore())
	if err := a.startGroup(t.Context()); err != nil {
		t.Fatal(err)
	}
	g := a.group.node.Load()
	defer g.Stop()
	raftID, err := g.FormRaftID()
	if err != nil {
		t.Fatal(err)
	}
	if err := g.Form(t.Context(), consensus.Epoch{N: 1, Node: 1}, []consensus.Member{
		{ID: 1, Raft: raftID, Role: consensus.Voter}, {ID: 2, Raft: 2, Role: consensus.Learner},
	}); err != nil {
		t.Fatal(err)
	}
	for i := 0; asked.Load() == 0; i++ {
		if i == 1000 {
			t.Fatal("the group sent its other member nothing")
		}
		g.Tick()
		time.Sleep(time.Millisecond)
	}

	ticked := make(chan struct{})
	go func() {
		defer close(ticked)
		for range 100 {
			g.Tick()
		}
	}()
	a.turns.closeAndWait()
	<-ticked
	before := asked.Load()
	for range 100 {
		g.Tick()
	}
	a.turns.Wait()
	if after := asked.Load(); after != before {
		t.Fatalf("the group sent %d batches after Run ended", after-before)
	}
}

// A Node whose consensus directory was opened in a file manager is still
// one in no group; a name the group may have written says which.
func TestFilesThatAreNoGroupsDoNotStopANode(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".DS_Store"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, nodes := range []Nodes{loneNode{}, unnamedNode{}} {
		a := New()
		a.Nodes, a.Consensus = nodes, dir
		openState(a, memStore())
		if err := a.startGroup(t.Context()); err != nil {
			t.Fatalf("%T: %v", nodes, err)
		}
	}
	kept := filepath.Join(dir, "unknown")
	if err := os.WriteFile(kept, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, nodes := range []Nodes{loneNode{}, unnamedNode{}} {
		a := New()
		a.Nodes, a.Consensus = nodes, dir
		openState(a, memStore())
		if err := a.startGroup(t.Context()); err == nil || !strings.Contains(err.Error(), kept) {
			t.Fatalf("%T beside a file that may be a group's: %v", nodes, err)
		}
	}
}

// A witness hosts no sessions.
func TestAWitnessHostsNoSessions(t *testing.T) {
	f := newFixtureWith(t, func(g *gate) Agent { return g }, func(a *App) { a.Witness = true })
	loadedPlugins(t, f)
	f.reject("unavailable", "session.create", &apppb.CreateSession{Agent: "gate", Id: sidA, Title: "t", Cwd: t.TempDir()})
	if f.app.routerKnown(context.Background(), "sticky") {
		t.Fatal("a witness hosts the in-process router")
	}
}
