package group

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/Bowl42/vandra/internal/app/internal/registrar"
)

// A peer's sticky history overflow for a generation this Node ended
// ordinarily is still received; ordinary evidence for it is not.
func TestStickyOverflowGossipAfterOrdinaryEnd(t *testing.T) {
	w := newNet(t, nodeA)
	w.form(voter(nodeA))
	n := w.nodes[nodeA]
	n.cfg.LoadLocal = n.cfg.Store.Load
	const peer = 10
	n.cfg.Peers = func() []uint64 { return []uint64{peer} }
	n.mu.Lock()
	defer n.mu.Unlock()
	for _, g := range []string{"g", "k"} {
		cmd := registrar.Command{Kind: registrar.KindInstance, Instance: "x", Key: "instance/x", Generation: g, IfRevision: n.m.Get("instance/x").Revision, Value: []byte(fmt.Sprintf(`{"id":"x","generation":%q}`, g))}
		if got := n.m.Apply(n.m.Applied+1, registrar.Proposal{Principal: "owner", Op: g, Command: cmd}); got.Err() != nil {
			t.Fatal(g, got)
		}
	}
	n.publishApplied()
	r := registrar.Restriction{Instance: "x", Generation: "g", Origin: fmt.Sprintf("%x", peer), Effect: "isolate", Hi: 1}
	send := func(e registrar.Evidence) {
		b, err := json.Marshal(restrictionMessage{"x", "g", registrar.Delta{Record: &r, Evidence: e}})
		if err != nil {
			t.Fatal(err)
		}
		n.receiveRestriction(peer, b)
	}
	send(registrar.Evidence{Ended: []string{"1"}})
	if n.local.held.Blocked("x", "g") {
		t.Fatal("held ordinary evidence for an ended generation")
	}
	send(registrar.Evidence{Overflow: true, Ended: []string{"1", "2", "3", "4", "5", "6", "7"}})
	if !n.local.held.Cells["x/g"].Overflow {
		t.Fatal("dropped sticky overflow of an ordinarily ended generation")
	}
}
