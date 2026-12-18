package group

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/Bowl42/vandra/internal/app/internal/consensus"
)

// A voter's word that a Node leads lapses once the configuration
// changes: while that voter sleeps, a leader it named and that was since
// removed is not heard on it. A learner's word counts for nothing.
func TestAWordForALeaderLapsesWithTheConfiguration(t *testing.T) {
	n := threeMembers(t, true)
	n.sleep(nodeA)
	n.until(time.Minute, "B leads", func() bool { l := n.ready(); return l != nil && l.cfg.Self == nodeB })
	b := n.nodes[nodeB]
	term := b.Status().Term + 100
	body, err := json.Marshal(status{Epoch: b.Status().Epoch, Applied: 1, Leader: stranger, Term: term, Conf: b.Status().Conf})
	if err != nil {
		t.Fatal(err)
	}
	b.Recv(laptop, envelope(kindStatus, body))
	if b.vouched(stranger, term) {
		t.Fatal("a learner's word was taken")
	}
	b.Recv(nodeA, envelope(kindStatus, body))
	if !b.vouched(stranger, term) {
		t.Fatal("a member's word was not taken")
	}
	n.changed(consensus.Change{Node: laptop, Remove: true})
	if b.vouched(stranger, term) {
		t.Fatal("a word said in another configuration still admits the Node it named")
	}
}

// A voter's word said before a Node was removed, arriving after the
// removal with no term passed, does not admit the removed Node: the word
// counts under the configuration its sayer had, not the receiver's.
func TestAWordSaidBeforeARemovalArrivingAfterItIsNotTaken(t *testing.T) {
	n := threeMembers(t, true)
	n.sleep(nodeA)
	n.until(time.Minute, "B leads", func() bool { l := n.ready(); return l != nil && l.cfg.Self == nodeB })
	b := n.nodes[nodeB]
	before := b.Status()
	n.changed(consensus.Change{Node: laptop, Remove: true})
	if b.Status().Term != before.Term {
		t.Fatalf("the term passed during the removal: %d to %d", before.Term, b.Status().Term)
	}
	say := func(conf uint64) []byte {
		body, err := json.Marshal(map[string]any{"epoch": before.Epoch, "applied": 1, "leader": laptop, "term": before.Term, "conf": conf})
		if err != nil {
			t.Fatal(err)
		}
		return envelope(kindStatus, body)
	}
	b.Recv(nodeA, say(before.Conf))
	if b.vouched(laptop, before.Term) {
		t.Fatal("a word said before the removal admits the removed Node")
	}
	b.Recv(nodeA, say(b.Status().Conf))
	if !b.vouched(laptop, before.Term) {
		t.Fatal("a word said under the current configuration was not taken")
	}
}
