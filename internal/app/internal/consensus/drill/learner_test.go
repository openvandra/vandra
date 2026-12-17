package drill

import (
	"strings"
	"testing"
	"time"

	"github.com/Bowl42/vandra/internal/app/internal/consensus"
)

func TestSleepingLearnerCatchesUpFromSnapshotLargerThanAMessage(t *testing.T) {
	c := threeMembers(t, true)
	for _, n := range c.nodes {
		n.SnapEvery = 50
	}
	c.mustPut(c.leader().ID, "k", "before")
	c.until(time.Minute, "laptop fresh", func() bool { return c.nodes[laptop].Fresh() })

	c.sleep(laptop)
	big := strings.Repeat("x", 8<<10)
	for i := range 200 {
		c.putRetry(c.leader().ID, "big/"+string(rune('a'+i%26))+string(rune('a'+i/26)), big)
	}
	c.mustPut(c.leader().ID, "k", "after")
	c.skip(24 * time.Hour)

	l := c.nodes[laptop]
	c.wake(laptop)
	if l.Fresh() {
		t.Fatal("a learner that slept a day is fresh on waking")
	}
	c.until(time.Minute, "laptop caught up", func() bool { return c.value(laptop, "k") == "after" })
	c.until(time.Minute, "laptop fresh again", l.Fresh)
	if len(l.doc.encode()) <= 1<<20 {
		t.Fatalf("snapshot of %d bytes is not larger than a message", len(l.doc.encode()))
	}
	if l.lastSnap == 0 {
		t.Fatal("laptop caught up from the log, not a snapshot")
	}
	if c.oversized != 0 || c.maxMessage > 1<<20 {
		t.Fatalf("oversized messages: %d, largest %d", c.oversized, c.maxMessage)
	}
}

func TestStampsAgeAcrossSleepAndPartition(t *testing.T) {
	c := threeMembers(t, true)
	c.grant(c.leader().ID, "route", "low", nil)
	c.until(time.Minute, "all allowed", func() bool {
		for _, n := range c.nodes {
			if !n.Allowed("sticky", 1, "route") {
				return false
			}
		}
		return true
	})

	// A laptop holding a ten-minute stamp sleeps a day and wakes cut off.
	c.sleep(laptop)
	c.skip(10 * time.Minute)
	c.partition(laptop)
	c.skip(24 * time.Hour)
	c.wake(laptop)
	c.run(30 * time.Second)
	if c.nodes[laptop].Allowed("sticky", 1, "route") {
		t.Fatal("laptop widened on a stamp a day old")
	}
	c.heal()
	c.until(time.Minute, "laptop fresh after contact", c.nodes[laptop].Fresh)

	// Two Nodes cut off from the majority hear each other: they keep
	// each other company but not fresh.
	c.lead(nodeB)
	c.partition(nodeA, laptop)
	c.run(50 * time.Minute)
	if !c.nodes[nodeA].Allowed("sticky", 1, "route") {
		t.Fatal("A stopped widening before the hour")
	}
	c.run(11 * time.Minute)
	for _, id := range []uint64{nodeA, laptop} {
		if c.nodes[id].Allowed("sticky", 1, "route") {
			t.Fatalf("%d still widens an hour after the last stamp", id)
		}
	}
	if !c.nodes[nodeB].Allowed("sticky", 1, "route") {
		t.Fatal("the majority side stopped widening")
	}
}

func TestTwoNodesWithoutWitnessBehaveAsOneWriter(t *testing.T) {
	c := newCluster(t, member(nodeA, consensus.Voter), member(laptop, consensus.Learner))
	c.electAny()
	c.grant(nodeA, "route", "low", nil)
	c.sleep(nodeA)
	if _, err := c.put(laptop, "k", "v"); err == nil {
		t.Fatal("learner wrote with the voter asleep")
	}
	r := c.nodes[laptop].Restrict("sticky", 1, "revoke:route", "person")
	if !c.nodes[laptop].Restricted("sticky", 1, "route", nil) {
		t.Fatal("restriction waited for the voter")
	}
	c.wake(nodeA)
	c.until(time.Minute, "restriction committed", func() bool { return c.nodes[nodeA].IsCommitted(r) })
	if c.nodes[nodeA].Allowed("sticky", 1, "route") {
		t.Fatal("voter widens past a committed revoke")
	}
}
