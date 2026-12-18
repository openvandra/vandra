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
	body, err := json.Marshal(status{Epoch: b.Status().Epoch, Applied: 1, Leader: stranger, Term: term})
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
