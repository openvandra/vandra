package group

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	"github.com/openvandra/vandra/internal/app/internal/consensus"
)

// The only trusted voter attests and then leaves the roster before the vote
// that completes the majority. No fence is written on its word.
func TestAdoptionDropsProofOfARemovedAnchor(t *testing.T) {
	for name, leaves := range map[string]bool{"stays": false, "leaves": true} {
		t.Run(name, func(t *testing.T) {
			// The third voter is not in the roster, so nodeB stays the only
			// one trusted.
			w := newNet(t, nodeA, nodeB, laptop)
			w.form(voter(nodeA), voter(nodeB), voter(laptop))
			n := w.nodes[nodeA]
			var version uint64
			peers := []uint64{nodeB, 5}
			n.cfg.LoadLocal = n.cfg.Store.(*memStore).LoadLocal
			n.cfg.RosterVersion = func() uint64 { return version }
			n.cfg.Peers = func() []uint64 { return peers }
			n.publishApplied()
			p := RecoveryPlan{Epoch: consensus.Epoch{N: 2, Node: 6}, Predecessor: n.m.Epoch, Lineage: n.ancestry()}
			ref := consensus.SnapshotRef{Epoch: p.Epoch, Term: 2, Index: 9, Digest: digest("winner"), Members: []consensus.Member{voter(nodeB), voter(5), voter(6)}}
			var votes []uint64
			n.cfg.Exchange = func(_ context.Context, id uint64, b []byte) ([]byte, error) {
				var q request
				if err := json.Unmarshal(b, &q); err != nil {
					return nil, err
				}
				if q.Kind != "attest" {
					return nil, ErrEvidence
				}
				if votes = append(votes, id); id == 5 && leaves {
					peers, version = []uint64{5}, version+1
				}
				return json.Marshal(reply{Nonce: q.Nonce, Plan: p.Digest(), Raft: id, Ref: &ref, Source: Survivor{Node: id, Epoch: p.Epoch, Members: ref.Members, Conf: 8}})
			}
			n.offerAdoption(nodeB, decision{Plan: p})
			if !slices.Equal(votes, []uint64{nodeB, 5}) {
				t.Fatal("votes", votes)
			}
			if fenced := n.repair.fence != nil; fenced == leaves || n.local.provisional == leaves {
				t.Fatal("fenced", fenced, "provisional", n.local.provisional)
			}
		})
	}
}

// fetching changes the roster while a snapshot is downloaded.
type fetching struct {
	Transport
	during func()
}

func (f fetching) Fetch(ctx context.Context, from uint64, d [32]byte) ([]byte, error) {
	f.during()
	return f.Transport.Fetch(ctx, from, d)
}

// A roster change during the download ends a sealed adoption only when it
// removes the sender. What is left to contact follows the new roster.
func TestSealedAdoptionAcrossARosterChange(t *testing.T) {
	for name, left := range map[string][]uint64{"another Node leaves": {nodeA}, "the sender leaves": {laptop}} {
		t.Run(name, func(t *testing.T) {
			w, jobs, d := sealedGroup(t)
			n := w.nodes[nodeB]
			old := n.m.Epoch
			var version uint64
			peers := []uint64{nodeA, laptop}
			n.cfg.RosterVersion = func() uint64 { return version }
			n.cfg.Peers = func() []uint64 { return peers }
			n.cfg.Transport = fetching{n.cfg.Transport, func() { peers, version = left, version+1 }}
			b, err := json.Marshal(d)
			if err != nil {
				t.Fatal(err)
			}
			n.Recv(nodeA, envelope(kindBootstrap, b))
			if len(jobs) != 1 {
				t.Fatal("the sealed adoption did not start")
			}
			(<-jobs)()
			if version != 1 {
				t.Fatal("nothing was downloaded")
			}
			if !slices.Contains(left, nodeA) {
				if n.m.Epoch != old {
					t.Fatal("adopted from a Node removed during the download")
				}
				return
			}
			if n.m.Epoch != d.Plan.Epoch || !slices.Equal(n.repair.installed.Left, left) {
				t.Fatal("an unrelated change ended the adoption", n.m.Epoch, n.repair.installed)
			}
		})
	}
}
