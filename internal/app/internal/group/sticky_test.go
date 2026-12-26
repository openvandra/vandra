package group

import (
	"encoding/json"
	"fmt"
	"slices"
	"testing"

	"github.com/openvandra/vandra/internal/app/internal/registrar"
)

// A peer's sticky history overflow for a generation this Node ended
// ordinarily is still received; ordinary evidence for it is not.
func TestStickyOverflowGossipAfterOrdinaryEnd(t *testing.T) {
	w := newNet(t, nodeA)
	w.form(voter(nodeA))
	n := w.nodes[nodeA]
	n.cfg.LoadLocal = n.cfg.Store.(*memStore).LoadLocal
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

// A permanent tombstone frees its held cell even after the bounded ended
// list has forgotten the generation, so the next isolation still fits.
func TestRetiredOverflowFreesHeldCell(t *testing.T) {
	w := newNet(t, nodeA)
	w.form(voter(nodeA))
	n := w.nodes[nodeA]
	n.cfg.LoadLocal = n.cfg.Store.(*memStore).LoadLocal
	n.mu.Lock()
	defer n.mu.Unlock()
	apply := func(op string, cmd registrar.Command) {
		if got := n.m.Apply(n.m.Applied+1, registrar.Proposal{Principal: "owner", VerifiedDevice: "owner", Op: op, Command: cmd}); got.Err() != nil {
			t.Fatal(op, got)
		}
	}
	instance := func(g string) {
		apply(g, registrar.Command{Kind: registrar.KindInstance, Instance: "x", Key: "instance/x", Generation: g, IfRevision: n.m.Get("instance/x").Revision, Value: []byte(fmt.Sprintf(`{"id":"x","generation":%q}`, g))})
	}
	instance("g")
	n.publishApplied()
	var h registrar.Restrictions
	sticky := registrar.Restriction{Instance: "x", Generation: "g", Origin: "o", Effect: "isolate", Hi: 1}
	evidence := registrar.Evidence{Overflow: true, Ended: []string{"1", "2", "3", "4", "5", "6", "7"}}
	if h.MergeIsolation("x", "g", evidence, &sticky) != registrar.CodeOK {
		t.Fatal("seed sticky cell")
	}
	for i := range registrar.MaxCells - 1 {
		r := registrar.Restriction{Instance: fmt.Sprint("i", i), Generation: "g", Origin: "o", Effect: "isolate", Hi: 1}
		if h.MergeIsolation(r.Instance, r.Generation, registrar.Evidence{}, &r) != registrar.CodeOK {
			t.Fatal("seed cell", i)
		}
	}
	n.local.mu.Lock()
	err := n.persistHeld(h)
	n.local.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	for i := range 9 {
		instance(fmt.Sprint("k", i))
		if i > 0 {
			continue
		}
		// The group learns the sticky overflow once g has ended.
		value, err := json.Marshal(registrar.Delta{Record: &sticky, Evidence: evidence})
		if err != nil {
			t.Fatal(err)
		}
		apply("restrict", registrar.Command{Kind: registrar.KindRestrict, Instance: "x", Generation: "g", Key: "instance/x", Value: value})
	}
	if n.m.Ended("x", "g") {
		t.Fatal("ended list still names g")
	}
	cell := n.m.Restrictions().Cells["x/g"]
	a := registrar.Retirement{Old: "g", Cell: cell.Digest(), Epoch: n.m.Epoch, Permanent: true, AllEvidence: true, Instance: n.m.Get("instance/x").Value, Ended: append(slices.Clone(cell.Ended), "g")}
	b, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	apply("retire", registrar.Command{Kind: registrar.KindRetire, Instance: "x", Generation: "k8", Key: "instance/x", IfRevision: n.m.Get("instance/x").Revision, Value: b})
	n.publishApplied()
	next := n.local.held.Clone()
	late := registrar.Restriction{Instance: "late", Generation: "g", Origin: "o", Effect: "isolate", Hi: 1}
	if n.local.held.Blocked("x", "g") || next.MergeIsolation("late", "g", registrar.Evidence{}, &late) != registrar.CodeOK {
		t.Fatal("retired overflow kept its held cell")
	}
}
