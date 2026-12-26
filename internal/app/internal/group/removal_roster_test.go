package group

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"

	"github.com/openvandra/vandra/internal/app/internal/consensus"
)

// fencedLearner is a Node outside d's group, fenced for d.
func fencedLearner(t *testing.T, d decision) (*Node, *adoption) {
	t.Helper()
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
	return n, a
}

// The one voter that proves a removal leaves the roster while another Node
// is still being asked. Its word no longer retires this Node.
func TestRemovalDropsProofOfARemovedVoter(t *testing.T) {
	fenced := func(t *testing.T) (*Node, func(), func() bool) {
		_, _, d := sealedGroup(t)
		n, a := fencedLearner(t, d)
		return n, func() { n.checkPendingRemoval(context.Background(), a, a.Raft) }, func() bool { return n.repair.fence.Removed }
	}
	installed := func(t *testing.T) (*Node, func(), func() bool) {
		w, jobs, _ := sealedGroup(t)
		n := w.nodes[nodeA]
		return n, func() {
			n.checkRemoval(n.repair.installed)
			(<-jobs)()
		}, n.retired
	}
	for name, setup := range map[string]func(*testing.T) (*Node, func(), func() bool){"fenced": fenced, "installed": installed} {
		for change, leaves := range map[string]bool{"stays": false, "leaves": true} {
			t.Run(name+" "+change, func(t *testing.T) {
				n, check, removed := setup(t)
				var version uint64
				answered := make(chan struct{})
				n.cfg.RosterVersion = func() uint64 { return version }
				n.cfg.Peers = func() []uint64 { return []uint64{nodeB, 5} }
				n.cfg.Exchange = func(_ context.Context, id uint64, b []byte) ([]byte, error) {
					var q request
					if err := json.Unmarshal(b, &q); err != nil {
						return nil, err
					}
					if id != nodeB {
						<-answered
						if leaves {
							version++
						}
						return nil, ErrEvidence
					}
					defer close(answered)
					epoch := consensus.Epoch{N: 2, Node: nodeA}
					return json.Marshal(reply{Nonce: q.Nonce, Plan: q.Reservation.Plan, Raft: q.Reservation.Raft, Source: Survivor{Epoch: epoch, Conf: 9, Members: []consensus.Member{voter(nodeB)}}})
				}
				before, err := n.cfg.LoadLocal(context.Background())
				if err != nil {
					t.Fatal(err)
				}
				check()
				after, err := n.cfg.LoadLocal(context.Background())
				if err != nil {
					t.Fatal(err)
				}
				if saved := !reflect.DeepEqual(before, after); saved == leaves || removed() == leaves {
					t.Fatal("saved", saved, "removed", removed())
				}
			})
		}
	}
}
