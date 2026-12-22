package group

import (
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
		return o.encode()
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
