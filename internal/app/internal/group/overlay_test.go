package group

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Bowl42/vandra/internal/app/internal/consensus"
	"github.com/Bowl42/vandra/internal/app/internal/registrar"
)

func narrowingNode(t *testing.T) (*Node, func() (registrar.Restriction, error)) {
	t.Helper()
	w := newNet(t, nodeA, nodeB)
	w.form(voter(nodeA), member(nodeB, consensus.Learner))
	n := w.nodes[nodeA]
	n.cfg.LoadLocal = n.cfg.Store.Load
	n.mu.Lock()
	cmd := registrar.Command{Kind: registrar.KindInstance, Instance: "x", Key: "instance/x", Generation: "g", IfRevision: n.m.Get("instance/x").Revision, Value: []byte(`{"id":"x","generation":"g"}`)}
	got := n.m.Apply(n.m.Applied+1, registrar.Proposal{Principal: "owner", Op: "install", Command: cmd})
	n.publishApplied()
	n.mu.Unlock()
	if got.Err() != nil {
		t.Fatal(got)
	}
	// Repeated disables of one generation take no new slot and raise the
	// watermark, and so the held version, every time.
	disable := func() (registrar.Restriction, error) {
		r := registrar.Restriction{Instance: "x", Generation: "g", Origin: n.Origin(), Effect: "disable"}
		return n.Take(r, n.AppliedEntry("instance/x").Revision)
	}
	return n, disable
}

// Narrowing that lands during every preparation cannot starve a
// replacement: after the optimistic attempts it waits for one commit, and
// is then admitted and kept.
func TestReplacementOutlastsNarrowing(t *testing.T) {
	n, disable := narrowingNode(t)
	attempts := 0
	var held chan registrar.Restriction
	prepare := func(o *overlay) error {
		attempts++
		landed := make(chan registrar.Restriction, 1)
		go func() {
			r, err := disable()
			if err != nil {
				t.Error(err)
			}
			landed <- r
		}()
		if attempts <= optimisticAttempts {
			<-landed
		} else {
			select {
			case <-landed:
				t.Error("narrowing was admitted during the held preparation")
			case <-time.After(100 * time.Millisecond):
			}
			held = landed
		}
		return o.encode(n.cfg.Network)
	}
	n.mu.Lock()
	err := n.replaceOverlay(prepare, func(o overlay) error {
		n.local.held = o.held
		n.local.version++
		return nil
	})
	n.mu.Unlock()
	if err != nil || attempts != optimisticAttempts+1 {
		t.Fatal(err, attempts)
	}
	r := <-held
	n.local.mu.Lock()
	kept := n.local.held.Watermark(r)
	n.local.mu.Unlock()
	if kept != r.Hi {
		t.Fatal("lost the narrowing admitted after the replacement", kept, r.Hi)
	}
}

// Snapshot replacement and explicit join finish under a writer that never
// stops, and every acknowledged narrowing survives them.
func TestNarrowingDuringOverlayReplacement(t *testing.T) {
	n, disable := narrowingNode(t)
	first, err := disable()
	if err != nil {
		t.Fatal(err)
	}
	acked := first.Hi
	stop, finished := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(finished)
		for {
			select {
			case <-stop:
				return
			default:
			}
			if r, err := disable(); err == nil {
				acked = max(acked, r.Hi)
			}
		}
	}()
	var failed error
	for range 8 {
		n.mu.Lock()
		m := n.m.AppliedView()
		m.Skip(n.m.Applied + 1)
		failed = n.saveReplacement(m)
		n.mu.Unlock()
		if failed != nil {
			break
		}
	}
	if failed == nil {
		failed = n.Join(consensus.Epoch{N: 2, Node: nodeB}, []consensus.Member{voter(nodeB), member(nodeA, consensus.Learner)})
	}
	close(stop)
	<-finished
	if failed != nil {
		t.Fatal(failed)
	}
	r := registrar.Restriction{Instance: "x", Generation: "g", Origin: n.Origin(), Effect: "disable"}
	if n.local.held.Watermark(r) < acked {
		t.Fatal("lost an acknowledged narrowing", acked, n.local.held.Watermark(r))
	}
}

// A snapshot that ends a held cell's generation frees room for the pending
// denial a full overlay deferred. One commit admits it and drops the
// pending row, so a restart is no longer closed. After a write with an
// unknown outcome the room admits nothing and the row stays.
func TestFreedCellAdmitsPendingDenial(t *testing.T) {
	for _, unknown := range []bool{false, true} {
		t.Run(fmt.Sprintf("unknown-%v", unknown), func(t *testing.T) { freedCell(t, unknown) })
	}
}

func freedCell(t *testing.T, unknown bool) {
	w := newNet(t, nodeA)
	w.form(voter(nodeA))
	n := w.nodes[nodeA]
	n.cfg.LoadLocal = n.cfg.Store.Load
	n.mu.Lock()
	defer n.mu.Unlock()
	instance := func(g string) {
		cmd := registrar.Command{Kind: registrar.KindInstance, Instance: "i0", Key: "instance/i0", Generation: g, IfRevision: n.m.Get("instance/i0").Revision, Value: []byte(fmt.Sprintf(`{"id":"i0","generation":%q}`, g))}
		if got := n.m.Apply(n.m.Applied+1, registrar.Proposal{Principal: "owner", Op: g, Command: cmd}); got.Err() != nil {
			t.Fatal(g, got)
		}
	}
	instance("g")
	n.publishApplied()
	var h registrar.Restrictions
	for i := range registrar.MaxCells {
		r := registrar.Restriction{Instance: fmt.Sprint("i", i), Generation: "g", Origin: "o", Effect: "isolate", Hi: 1}
		if h.MergeIsolation(r.Instance, r.Generation, registrar.Evidence{}, &r) != registrar.CodeOK {
			t.Fatal("seed cell", i)
		}
	}
	late := registrar.Restriction{Instance: "late", Generation: "g", Origin: "o", Effect: "isolate", Hi: 1}
	n.local.mu.Lock()
	err := n.persistHeld(h)
	deferred := n.deferRestriction(restrictionMessage{late.Instance, late.Generation, registrar.Delta{Record: &late}})
	n.local.mu.Unlock()
	if err != nil || deferred != nil || !n.local.closed() {
		t.Fatal("seed pending denial", err, deferred)
	}
	n.local.uncertain = unknown
	instance("k")
	n.publishApplied()
	l := &n.local
	if unknown {
		rows, err := n.cfg.LoadLocal(context.Background())
		if err != nil || rows["pending"] == nil || l.pending == nil || !l.closed() || !l.held.Blocked("i0", "g") {
			t.Fatal("an unknown outcome was settled without reading it again", err)
		}
		return
	}
	if l.closed() || !l.held.Blocked("late", "g") || l.held.Blocked("i0", "g") {
		t.Fatal("freed room did not admit the pending denial")
	}
	rows, err := n.cfg.LoadLocal(context.Background())
	if err != nil || rows["pending"] != nil || rows["held"] == nil {
		t.Fatal("pending row outlived its admission", err)
	}
}

// An adoption's overlay, captured before narrowing that keeps landing,
// installs with that narrowing kept and returns the cut it leaves.
func TestInstallOverlayKeepsConcurrentNarrowing(t *testing.T) {
	n, disable := narrowingNode(t)
	token, h := heldCut(t, n)
	extra := registrar.Restriction{Instance: "y", Generation: "g", Origin: "o", Effect: "isolate", Hi: 1}
	if h.MergeIsolation("y", "g", registrar.Evidence{}, &extra) != registrar.CodeOK {
		t.Fatal("seed adoption evidence")
	}
	first, err := disable()
	if err != nil {
		t.Fatal(err)
	}
	acked := first.Hi
	stop, finished := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(finished)
		for {
			select {
			case <-stop:
				return
			default:
			}
			if r, err := disable(); err == nil {
				acked = max(acked, r.Hi)
			}
		}
	}()
	next, err := n.installOverlay(token, h)
	close(stop)
	<-finished
	if err != nil {
		t.Fatal(err)
	}
	roster := n.roster()
	n.mu.Lock()
	n.local.mu.Lock()
	now := n.cutLocked(roster)
	held := n.local.held
	n.local.mu.Unlock()
	n.mu.Unlock()
	r := registrar.Restriction{Instance: "x", Generation: "g", Origin: n.Origin(), Effect: "disable"}
	if !held.Blocked("y", "g") || held.Watermark(r) < acked {
		t.Fatal("lost adoption evidence or acknowledged narrowing", held.Watermark(r), acked)
	}
	if next.Held <= token.Held || next.Held > now.Held {
		t.Fatal("returned a stale cut", token.Held, next.Held, now.Held)
	}
}

// heldCut captures a cut and its held overlay as a probe would.
func heldCut(t *testing.T, n *Node) (cut, registrar.Restrictions) {
	t.Helper()
	roster := n.roster()
	n.mu.Lock()
	n.local.mu.Lock()
	token, h := n.cutLocked(roster), n.local.held.Clone()
	n.local.mu.Unlock()
	n.mu.Unlock()
	if token == (cut{}) {
		t.Fatal("no cut")
	}
	return token, h
}

// rosterStore lets the live roster change inside the overlay's transaction,
// after every check under the locks.
type rosterStore struct {
	Store
	during func()
}

func (s rosterStore) Update(ctx context.Context, fn func(registrar.Tx) error) error {
	s.during()
	return s.Store.Update(ctx, fn)
}

// A roster change that lands while the overlay is saved is not adopted
// into the cut a later stage compares.
func TestInstallOverlayKeepsCapturedRoster(t *testing.T) {
	n, _ := narrowingNode(t)
	var left atomic.Bool
	n.cfg.Peers = func() []uint64 {
		if left.Load() {
			return nil
		}
		return []uint64{nodeB}
	}
	token, h := heldCut(t, n)
	n.cfg.Store = rosterStore{n.cfg.Store, func() { left.Store(true) }}
	next, err := n.installOverlay(token, h)
	if !errors.Is(err, ErrChanged) || next.Roster != token.Roster {
		t.Fatal("adopted a roster that changed during the install", err)
	}
}

// Pending or uncertain local state may differ from what is durable, so an
// adoption's overlay is not saved over it, even with the version unchanged.
// The evidence is another origin of a cell already held, so a full overlay
// has room for it and only the state refuses it.
func TestInstallOverlayRefusesAmbiguousLocalState(t *testing.T) {
	cases := map[string]func(*testing.T, *Node, func() (registrar.Restriction, error)){
		"pending denial": func(t *testing.T, n *Node, _ func() (registrar.Restriction, error)) {
			var h registrar.Restrictions
			for i := range registrar.MaxCells {
				r := registrar.Restriction{Instance: fmt.Sprint("i", i), Generation: "g", Origin: "o", Effect: "isolate", Hi: 1}
				if h.MergeIsolation(r.Instance, r.Generation, registrar.Evidence{}, &r) != registrar.CodeOK {
					t.Fatal("seed cell", i)
				}
			}
			late := registrar.Restriction{Instance: "late", Generation: "g", Origin: "o", Effect: "isolate", Hi: 1}
			n.local.mu.Lock()
			defer n.local.mu.Unlock()
			if n.persistHeld(h) != nil || n.deferRestriction(restrictionMessage{late.Instance, late.Generation, registrar.Delta{Record: &late}}) != nil {
				t.Fatal("seed pending denial")
			}
		},
		"failed narrowing": func(t *testing.T, n *Node, disable func() (registrar.Restriction, error)) {
			s := n.cfg.Store.(*memStore)
			s.fail = true
			if _, err := disable(); err == nil {
				t.Fatal("narrowing saved through a failing store")
			}
			s.fail = false
		},
	}
	for name, ambiguous := range cases {
		t.Run(name, func(t *testing.T) {
			n, disable := narrowingNode(t)
			token, h := heldCut(t, n)
			extra := registrar.Restriction{Instance: "i0", Generation: "g", Origin: "p", Effect: "isolate", Hi: 1}
			if h.MergeIsolation("i0", "g", registrar.Evidence{}, &extra) != registrar.CodeOK {
				t.Fatal("seed adoption evidence")
			}
			ambiguous(t, n, disable)
			before, err := n.cfg.LoadLocal(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			if full := n.local.held.Clone(); full.Merge(h) != registrar.CodeOK {
				t.Fatal("the overlay has no room for the evidence")
			}
			if _, err = n.installOverlay(token, h); !errors.Is(err, ErrChanged) {
				t.Fatal("installed over ambiguous local state", err)
			}
			after, err := n.cfg.LoadLocal(context.Background())
			_, installed := n.local.held.Cells["i0/g"].Origins["p"]
			if err != nil || !bytes.Equal(before["held"], after["held"]) || installed {
				t.Fatal("saved the overlay over ambiguous local state", err)
			}
		})
	}
}

// Narrowing that became durable although its write reported failure, while
// a replacement was being prepared from the copy without it, survives every
// writer of the held overlay and is in force after a restart.
func TestUnknownNarrowingOutlivesReplacement(t *testing.T) {
	type commit func(*Node, *registrar.Machine, preparedRows, overlay) error
	for name, commit := range map[string]commit{
		"snapshot": func(n *Node, m *registrar.Machine, p preparedRows, o overlay) error {
			return n.commitReplacement(m, p, o)
		},
		"join": func(n *Node, _ *registrar.Machine, _ preparedRows, o overlay) error {
			members := []consensus.Member{voter(nodeB), member(nodeA, consensus.Learner)}
			return n.commitJoin(&joinState{Epoch: consensus.Epoch{N: 2, Node: nodeB}, Members: members, Nonce: nodeA}, o)
		},
		"publish": func(n *Node, _ *registrar.Machine, _ preparedRows, o overlay) error { return n.publishView(o) },
		"persist": func(n *Node, _ *registrar.Machine, _ preparedRows, o overlay) error { return n.persistHeld(o.held) },
	} {
		t.Run(name, func(t *testing.T) {
			n, disable := narrowingNode(t)
			ctx, store := context.Background(), n.cfg.Store
			if err := store.Update(ctx, n.m.Save); err != nil {
				t.Fatal(err)
			}
			m, rows := n.m.AppliedView(), preparedRows{}
			if err := m.Save(rows); err != nil {
				t.Fatal(err)
			}
			var lost registrar.Restriction
			prepare := func(o *overlay) error {
				n.cfg.Store = cutStore{store, true}
				r, err := disable()
				n.cfg.Store = store
				if err == nil {
					t.Fatal("the narrowing reported success")
				}
				lost, o.view = r, m
				return o.encode(n.cfg.Network)
			}
			n.mu.Lock()
			err := n.replaceOverlay(prepare, func(o overlay) error { return commit(n, m, rows, o) })
			n.mu.Unlock()
			// Publishing still shows the view, and only leaves held alone.
			if name != "publish" && !errors.Is(err, registrar.ErrUnavailable) {
				t.Fatal("replaced held state of unknown outcome", err)
			}
			n.Stop()
			reopened, err := New(ctx, n.cfg)
			if err != nil {
				t.Fatal(err)
			}
			if lost.Hi == 0 || reopened.local.held.Watermark(lost) < lost.Hi || reopened.local.closed() {
				t.Fatal("lost durable narrowing", lost.Hi, reopened.local.held.Watermark(lost))
			}
		})
	}
}
