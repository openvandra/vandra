package group

import (
	"fmt"
	"testing"

	"github.com/Bowl42/vandra/internal/app/internal/consensus"
	"github.com/Bowl42/vandra/internal/app/internal/registrar"
)

// Snapshot replacement and explicit join fold and encode the overlay off
// the local gate. Narrowing proceeds meanwhile and every acknowledged
// narrowing survives the commit.
func TestNarrowingDuringOverlayReplacement(t *testing.T) {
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
	take := func(i int) (registrar.Restriction, error) {
		r := registrar.Restriction{Instance: "x", Generation: "g", Origin: n.Origin(), Effect: "revoke", Permission: fmt.Sprint("p", i)}
		return n.Take(r, n.AppliedEntry("instance/x").Revision)
	}
	replacement := func() *registrar.Machine {
		m := n.m.AppliedView()
		m.Skip(n.m.Applied + 1)
		return m
	}

	// A narrowing acknowledged after preparation invalidates it.
	n.mu.Lock()
	m := replacement()
	prepared := preparedRows{}
	err := m.Save(prepared)
	o, perr := n.prepareOverlay(func(*registrar.Restrictions) (bool, error) { return true, nil })
	first, terr := take(0)
	done, cerr := n.commitReplacement(m, prepared, o, m.AppliedView())
	n.mu.Unlock()
	if err != nil || perr != nil || terr != nil || done || cerr != nil {
		t.Fatal("committed an overlay prepared before a narrowing", err, perr, terr, done, cerr)
	}
	acked := []registrar.Restriction{first}

	stop, finished := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(finished)
		for i := 1; i < 256; i++ {
			select {
			case <-stop:
				return
			default:
			}
			if r, err := take(i); err == nil {
				acked = append(acked, r)
			}
		}
	}()
	var failed error
	for range 8 {
		n.mu.Lock()
		failed = n.saveReplacement(replacement())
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
	for _, r := range acked {
		if n.local.held.Watermark(r) != r.Hi {
			t.Fatal("lost an acknowledged narrowing", r)
		}
	}
}
