package group

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"reflect"
	"sync/atomic"
	"testing"

	"github.com/openvandra/vandra/internal/app/internal/consensus"
)

// A Node that leaves the roster and returns before stage takes its lock, for
// either check, still ends the cut, although Peers lists the same Nodes.
func TestStageRefusesRosterDrift(t *testing.T) {
	for name, reads := range map[string]int{"before the first check": 0, "between the checks": 1} {
		t.Run(name, func(t *testing.T) {
			w := newNet(t, nodeA)
			w.form(voter(nodeA))
			n := w.nodes[nodeA]
			n.cfg.LoadLocal = n.cfg.Store.(*memStore).LoadLocal
			n.cfg.Peers = func() []uint64 { return nil }
			n.cfg.Exchange = func(context.Context, uint64, []byte) ([]byte, error) { return nil, ErrEvidence }
			ctx := context.Background()
			p, err := n.PreviewRecovery(ctx, RecoveryRequest{Principal: "person", Op: "drift", Force: true})
			if err != nil {
				t.Fatal(err)
			}
			c, err := n.round(ctx, p)
			if err != nil {
				t.Fatal(err)
			}
			if err = c.reserveMembers(ctx, n, "seal"); err != nil {
				t.Fatal(err)
			}
			h := p.Digest()
			d := decision{Plan: p, Signature: ed25519.Sign(n.repair.key, h[:])}
			before, err := n.cfg.LoadLocal(ctx)
			if err != nil {
				t.Fatal(err)
			}
			old, seen := n.m.Epoch, 0
			n.cfg.RosterVersion = func() uint64 {
				if n.mu.TryLock() {
					n.mu.Unlock()
					t.Error("the version was read outside the lock")
				}
				if seen++; seen <= reads {
					return c.cut.Roster
				}
				return c.cut.Roster + 2
			}
			if err = n.stage(ctx, d, c.image, c.cut, c.audit, nil); !errors.Is(err, ErrChanged) || seen != reads+1 {
				t.Fatal("staged over a changed roster", err, seen)
			}
			after, err := n.cfg.LoadLocal(ctx)
			if err != nil || !reflect.DeepEqual(before, after) || n.m.Epoch != old {
				t.Fatal("a refused stage was saved", err)
			}
		})
	}
}

// The roster changes after a seal's asker was found in it and before the
// lock: the seal is refused and not saved.
func TestSealRefusesRosterDrift(t *testing.T) {
	for name, changes := range map[string]uint64{"unchanged": 0, "changed": 1, "changed back": 2} {
		t.Run(name, func(t *testing.T) {
			// The asker is a voter; the third takes no part.
			w := newNet(t, nodeA, nodeB, laptop)
			w.form(voter(nodeA), voter(nodeB), voter(laptop))
			n := w.nodes[nodeA]
			n.publishApplied()
			var version, pending uint64
			n.cfg.LoadLocal = n.cfg.Store.(*memStore).LoadLocal
			n.cfg.RosterVersion = func() uint64 { return version }
			n.cfg.Peers = func() []uint64 {
				version += pending
				return []uint64{nodeB}
			}
			ctx := context.Background()
			ask := func(q request) (reply, error) {
				q.Network = testNetwork
				b, err := json.Marshal(q)
				if err != nil {
					t.Fatal(err)
				}
				b, err = n.RecoveryQuery(ctx, nodeB, b)
				var r reply
				if err == nil {
					err = json.Unmarshal(b, &r)
				}
				if r.Failed {
					err = ErrEvidence
				}
				return r, err
			}
			r := reservation{Serial: 1, Attempt: newIncarnation(), Epoch: consensus.Epoch{N: n.m.Epoch.N + 1, Node: nodeB}, Key: make([]byte, ed25519.PublicKeySize)}
			nonce := newIncarnation()
			if _, err := ask(request{Kind: "probe", Nonce: nonce, Reservation: r}); err != nil {
				t.Fatal(err)
			}
			got, err := ask(request{Kind: "reserve", Nonce: nonce, Reservation: r})
			if err != nil {
				t.Fatal(err)
			}
			before, err := n.cfg.LoadLocal(ctx)
			if err != nil {
				t.Fatal(err)
			}
			r.Raft, r.Plan = got.Raft, [32]byte{1}
			pending = changes
			_, err = ask(request{Kind: "seal", Nonce: nonce, Reservation: r})
			after, loadErr := n.cfg.LoadLocal(ctx)
			if loadErr != nil {
				t.Fatal(loadErr)
			}
			saved := !reflect.DeepEqual(before, after)
			if changes == 0 && (err != nil || !saved) || changes != 0 && (err == nil || saved) {
				t.Fatal("seal", err, "saved", saved)
			}
		})
	}
}

// Evidence gathered for a roster that has since changed makes no plan, even
// when the change lands before the first Node is asked.
func TestRoundRefusesRosterReadBeforeItsCut(t *testing.T) {
	w := newNet(t, nodeA)
	w.form(voter(nodeA))
	n := w.nodes[nodeA]
	var version uint64
	n.cfg.LoadLocal = n.cfg.Store.(*memStore).LoadLocal
	n.cfg.RosterVersion = func() uint64 { return version }
	n.cfg.Peers = func() []uint64 { version++; return nil }
	n.cfg.Exchange = func(context.Context, uint64, []byte) ([]byte, error) { return nil, ErrEvidence }
	if _, err := n.PreviewRecovery(context.Background(), RecoveryRequest{Principal: "person", Op: "drift", Force: true}); !errors.Is(err, ErrChanged) {
		t.Fatal("planned over a changed roster", err)
	}
}

// The roster changes while the round saves its own reservation, after its
// evidence was last checked. The preview is not published.
func TestPreviewRefusesRosterDriftAfterItsCut(t *testing.T) {
	w := newNet(t, nodeA)
	w.form(voter(nodeA))
	n := w.nodes[nodeA]
	var version atomic.Uint64
	n.cfg.LoadLocal = n.cfg.Store.(*memStore).LoadLocal
	n.cfg.RosterVersion = version.Load
	n.cfg.Peers = func() []uint64 { return nil }
	n.cfg.Exchange = func(context.Context, uint64, []byte) ([]byte, error) { return nil, ErrEvidence }
	n.cfg.Store = rosterStore{n.cfg.Store, func() { version.Add(1) }}
	_, err := n.PreviewRecovery(context.Background(), RecoveryRequest{Principal: "person", Op: "drift", Force: true})
	if !errors.Is(err, ErrChanged) || n.repair.preview != nil {
		t.Fatal("published a preview of a changed roster", err)
	}
}
