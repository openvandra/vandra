package group

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/openvandra/vandra/internal/app/internal/consensus"
	"github.com/openvandra/vandra/internal/app/internal/registrar"
)

// counted reports whether n, which has heard from no other of its three
// voters, counts one as reachable for a membership change.
func counted(t *testing.T, n *Node) bool {
	t.Helper()
	_, err := n.ChangeMembers(consensus.Change{Node: 5, Raft: 5, Role: consensus.Learner})
	if !errors.Is(err, ErrNoMajority) && !errors.Is(err, consensus.ErrNotLeader) {
		t.Fatal("scenario", err)
	}
	return !errors.Is(err, ErrNoMajority)
}

// Only a message that shows its sender takes part in this group makes it
// reachable for a membership change. Recovery sees the sender either way.
func TestOnlyTakingPartIsReachability(t *testing.T) {
	inEpoch := func(e consensus.Epoch) (raft, state []byte) {
		env := binary.BigEndian.AppendUint64(nil, e.N)
		body, err := json.Marshal(status{Epoch: e})
		if err != nil {
			t.Fatal(err)
		}
		return envelope(kindRaft, binary.BigEndian.AppendUint64(env, e.Node)), envelope(kindStatus, body)
	}
	raft, state := inEpoch(consensus.Epoch{N: 1, Node: nodeA})
	oldRaft, oldState := inEpoch(consensus.Epoch{N: 1, Node: laptop})
	message := func(b []byte) func(*Node) { return func(n *Node) { n.Recv(nodeB, b) } }
	for name, c := range map[string]struct {
		send  func(*Node)
		count bool
	}{
		"raft":                   {message(raft), true},
		"raft of another epoch":  {message(oldRaft), false},
		"state":                  {message(state), true},
		"state of another epoch": {message(oldState), false},
		"stamp":                  {message(envelope(kindStamp, []byte("{}"))), false},
		"bootstrap":              {message(envelope(kindBootstrap, nil)), false},
		"installed":              {message(envelope(kindInstalled, nil)), false},
		"recovery query":         {func(n *Node) { _, _ = n.RecoveryQuery(context.Background(), nodeB, []byte("{}")) }, false},
	} {
		t.Run(name, func(t *testing.T) {
			w := newNet(t, nodeA, nodeB, laptop)
			w.form(voter(nodeA), voter(nodeB), voter(laptop))
			n := w.nodes[nodeA]
			n.cfg.LoadLocal = n.cfg.Store.(*memStore).LoadLocal
			n.cfg.Peers = func() []uint64 { return []uint64{nodeB, laptop} }
			c.send(n)
			if !n.heardSince(nodeB, w.now) {
				t.Fatal("recovery did not see the sender")
			}
			if counted(t, n) != c.count {
				t.Fatal("counted as reachable:", !c.count)
			}
		})
	}
}

// A fenced Node goes on spreading what it narrowed. That does not make it
// a voter a membership change can rely on.
func TestAFencedNodeIsNotReachable(t *testing.T) {
	_, _, d := sealedGroup(t)
	fenced, _ := fencedLearner(t, d)
	w, id := fenced.cfg.Transport.(endpoint).n, fenced.cfg.Self
	fenced.cfg.Go = func(func()) {}
	fenced.cfg.Peers = func() []uint64 { return []uint64{nodeA} }
	r := registrar.Restriction{Instance: "x", Generation: "g", Origin: fmt.Sprintf("%x", id), Effect: "isolate", Hi: 1}
	if code := fenced.local.held.Hold(r); code != registrar.CodeOK {
		t.Fatal(code)
	}
	for range gossipEvery {
		fenced.Tick()
	}
	sent := w.queues[[2]uint64{id, nodeA}]
	if len(sent) == 0 || slices.ContainsFunc(sent, func(m []byte) bool { return m[0] != kindRestriction }) {
		t.Fatal("scenario", len(sent))
	}
	w.deliver()
	n := w.nodes[nodeA]
	if !n.heardSince(id, w.now) {
		t.Fatal("recovery did not see the fenced Node")
	}
	if counted(t, n) {
		t.Fatal("counted a fenced Node")
	}
}

type countedStore struct {
	Store
	writes int
}

func (s *countedStore) Update(ctx context.Context, fn func(registrar.Tx) error) error {
	s.writes++
	return s.Store.Update(ctx, fn)
}

// A Node that failed may hold a state ahead of what was written: its ticks
// save nothing of it.
func TestAFailedNodeSavesNothing(t *testing.T) {
	for _, failed := range []bool{false, true} {
		w := newNet(t, nodeA)
		w.form(voter(nodeA))
		n := w.nodes[nodeA]
		n.cfg.LoadLocal = n.cfg.Store.(*memStore).LoadLocal
		store := &countedStore{Store: n.cfg.Store}
		n.cfg.Store = store
		if failed {
			n.mu.Lock()
			n.fail(errors.New("injected store failure"))
			n.mu.Unlock()
		}
		for range gossipEvery {
			n.Tick()
		}
		if saved := store.writes > 0; saved == failed {
			t.Fatal("failed", failed, "writes", store.writes)
		}
	}
}
