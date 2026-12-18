package group

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Bowl42/vandra/internal/app/internal/consensus"
	"github.com/Bowl42/vandra/internal/app/internal/registrar"
)

func others(n *net, id uint64) []uint64 {
	var out []uint64
	for _, o := range n.ids {
		if o != id {
			out = append(out, o)
		}
	}
	return out
}

// Each of two Nodes and a witness in turn down: writes go on through the
// others, and the one that comes back catches up.
func TestWritesContinueWhileAnyOneIsDown(t *testing.T) {
	n := threeMembers(t, false)
	for i, id := range []uint64{nodeA, nodeB, witness} {
		n.crash(id)
		through := others(n, id)[0]
		n.mustPut(through, "k", fmt.Sprint(i))
		n.restart(id)
		n.until(time.Minute, "the restarted member catches up", func() bool { return n.value(id, "k") == fmt.Sprint(i) })
	}
}

// A leader cut off from the majority commits nothing; the majority
// elects; the returning member does not disrupt it and adopts its state.
func TestPartitionedLeaderStopsAndMajorityElects(t *testing.T) {
	n := threeMembers(t, false)
	old := n.leader()
	n.mustPut(old.cfg.Self, "k", "1")
	n.partition(old.cfg.Self)
	if r, err := n.write(old.cfg.Self, put("lost", "x")); err == nil {
		t.Fatalf("a leader cut off from the majority applied a write: %+v", r)
	}
	n.until(20*time.Second, "the majority elects", func() bool {
		l := n.ready()
		return l != nil && l != old
	})
	now := n.ready()
	n.mustPut(now.cfg.Self, "k", "2")
	term := n.term()
	n.heal()
	n.run(20 * time.Second)
	if n.ready() != now || n.term() != term {
		t.Fatalf("the returning member disrupted the leader: term %d → %d", term, n.term())
	}
	if n.value(old.cfg.Self, "k") != "2" || n.value(old.cfg.Self, "lost") != "" {
		t.Fatal("the returning member kept its own state")
	}
}

// Two writes on one if_revision: the one applied second fails, on every
// Node alike, whatever it was checked against when proposed.
func TestRacingWritesFailAtApply(t *testing.T) {
	n := threeMembers(t, false)
	base := n.mustPut(nodeA, "k", "0")
	c1, c2 := put("k", "1"), put("k", "2")
	c1.IfRevision, c2.IfRevision = base.Revision, base.Revision
	p := func(c registrar.Command) registrar.Proposal {
		return registrar.Proposal{Op: nextOp(), Principal: "person", At: 1, Command: c}
	}
	w1, err1 := n.nodes[nodeA].Submit(p(c1))
	w2, err2 := n.nodes[nodeB].Submit(p(c2))
	if err1 != nil || err2 != nil {
		t.Fatal(err1, err2)
	}
	n.until(10*time.Second, "both answered", func() bool { return done(w1) && done(w2) })
	_, e1 := w1.Result()
	_, e2 := w2.Result()
	if (e1 == nil) == (e2 == nil) || !errors.Is(errors.Join(e1, e2), registrar.ErrConflict) {
		t.Fatalf("racing writes: %v, %v", e1, e2)
	}
	n.run(2 * time.Second)
	if a, b := n.value(nodeA, "k"), n.value(nodeB, "k"); a != b {
		t.Fatalf("Nodes disagree: %q %q", a, b)
	}
}

// A leader that slept answers no read from the state it held: a read
// needs a majority to confirm the index first.
func TestSleptLeaderAnswersNoStaleRead(t *testing.T) {
	n := threeMembers(t, false)
	old := n.leader()
	n.mustPut(old.cfg.Self, "k", "old")
	n.sleep(old.cfg.Self)
	n.until(20*time.Second, "another leader", func() bool { return n.ready() != nil })
	n.mustPut(n.ready().cfg.Self, "k", "new")
	n.wake(old.cfg.Self)
	// Woken, it still believes it leads until it hears otherwise.
	r, err := old.startRead("k")
	if err == nil {
		n.until(10*time.Second, "the read is answered", func() bool {
			select {
			case <-r.done:
				return true
			default:
				return false
			}
		})
		if r.err == nil && string(r.entry.Value) != "new" {
			t.Fatalf("a woken leader answered %q", r.entry.Value)
		}
	}
}

// A laptop asleep while the others write far past a snapshot, with more
// state than fits a message, catches up from the snapshot blob.
func TestLearnerFarBehindCatchesUpFromSnapshot(t *testing.T) {
	n := newNet(t, nodeA, nodeB, witness, laptop)
	for _, id := range n.ids {
		n.cfgs[id] = withSnapEvery(n.cfgs[id], 8)
		n.nodes[id].cfg.SnapEvery = 8
	}
	n.form(voter(nodeA), voter(nodeB), member(witness, consensus.Witness), member(laptop, consensus.Learner))
	ld := n.leader()
	n.sleep(laptop)
	// Values near the entry bound once encoded; together past a message.
	big := strings.Repeat("v", 40<<10)
	for i := range 24 {
		n.mustPut(ld.cfg.Self, fmt.Sprint("big/", i), big)
	}
	n.wake(laptop)
	n.until(2*time.Minute, "the laptop catches up", func() bool { return n.value(laptop, "big/23") == big })
	if n.largest > consensus.MaxMessageSize+1 {
		t.Fatalf("a message of %d bytes", n.largest)
	}
	if n.nodes[laptop].Applied() < 24 {
		t.Fatalf("laptop at %d", n.nodes[laptop].Applied())
	}
}

func withSnapEvery(c Config, every uint64) Config { c.SnapEvery = every; return c }

// The witness and one Node commit what the other lacks; that Node down,
// the witness leads and hands over to a Node voter as soon as one has
// caught up.
func TestWitnessLeadsUntilANodeCatchesUp(t *testing.T) {
	n := threeMembers(t, false)
	n.partition(nodeB)
	n.lead(nodeA)
	n.mustPut(nodeA, "k", "ahead")
	n.crash(nodeA)
	n.heal()
	n.until(time.Minute, "a Node voter leads again", func() bool {
		l := n.ready()
		return l != nil && l.cfg.Self == nodeB && l.Status().Term == n.term()
	})
	if n.value(nodeB, "k") != "ahead" {
		t.Fatal("the Node that was behind leads without the entry it lacked")
	}
}

// A voter is added as a learner and promoted once caught up, one is
// removed, and changes that would break the rules are refused.
func TestMembershipChanges(t *testing.T) {
	n := threeMembers(t, false)
	n.add(laptop)
	if err := n.nodes[laptop].Join(consensus.Epoch{N: 1, Node: nodeA}, append(n.leader().Members(), member(laptop, consensus.Learner))); err != nil {
		t.Fatal(err)
	}
	n.run(2 * time.Second)
	if err := n.leader().ChangeMembers(consensus.Change{Node: laptop, Role: consensus.Voter}); err != nil {
		t.Fatal(err)
	}
	// Two Node voters and a witness: a third Node voter makes four votes
	// with a witness, which is allowed.
	n.until(time.Minute, "the laptop is promoted", func() bool {
		for _, m := range n.ready().Members() {
			if m.ID == laptop && m.Role == consensus.Voter {
				return true
			}
		}
		return false
	})
	n.mustPut(n.ready().cfg.Self, "after", "promote")
	if err := n.ready().ChangeMembers(consensus.Change{Node: witness, Remove: true}); err != nil {
		t.Fatalf("removing the witness from three Node voters: %v", err)
	}
	n.until(time.Minute, "the witness is removed", func() bool { return len(n.ready().Members()) == 3 })
	n.crash(nodeB)
	n.crash(laptop)
	n.run(6 * time.Second)
	if err := n.nodes[nodeA].ChangeMembers(consensus.Change{Node: laptop, Remove: true}); !errors.Is(err, ErrTwoVoters) && !errors.Is(err, ErrNoMajority) {
		t.Fatalf("a change leaving two voters, or no reachable majority: %v", err)
	}
}

// A transfer under load moves leadership without losing a write.
func TestTransferUnderLoad(t *testing.T) {
	n := threeMembers(t, false)
	from := n.leader().cfg.Self
	to := nodeA
	if from == nodeA {
		to = nodeB
	}
	var ws []*Pending
	for i := range 40 {
		w, err := n.nodes[from].Submit(registrar.Proposal{Op: nextOp(), Principal: "load", At: 1, Command: put(fmt.Sprint("l", i), "v")})
		if err == nil {
			ws = append(ws, w)
		}
		if i == 10 {
			_ = n.nodes[from].Transfer(to)
		}
		n.step()
	}
	n.until(30*time.Second, "every write answered", func() bool {
		for _, w := range ws {
			if !done(w) {
				return false
			}
		}
		return true
	})
	for _, w := range ws {
		if _, err := w.Result(); err != nil && !errors.Is(err, ErrExpired) {
			t.Fatalf("a write failed across a transfer: %v", err)
		}
	}
	if l := n.leader(); l.cfg.Self != to {
		t.Fatalf("leader is %d, not %d", l.cfg.Self, to)
	}
}

// A new leader is not ready until it has applied an entry of its own
// term, so it acts on no state older than what was committed.
func TestNewLeaderReadyOnlyAfterItsOwnEntry(t *testing.T) {
	n := threeMembers(t, false)
	for range 3 {
		n.crash(n.leader().cfg.Self)
		for range 200 {
			n.step()
			for _, id := range n.ids {
				nd := n.nodes[id]
				if n.up(id) && nd.Ready() && nd.readyTerm != nd.Status().Term {
					t.Fatal("ready before applying its own term's entry")
				}
			}
		}
		for _, id := range n.ids {
			if n.down[id] {
				n.restart(id)
			}
		}
	}
}

// A state hash that differs from a peer's at the same index stops both
// from widening.
func TestDivergedHashesStopWidening(t *testing.T) {
	n := newNet(t, nodeA)
	n.form(voter(nodeA))
	n.leader()
	a := n.nodes[nodeA]
	if !a.Fresh() {
		t.Fatal("a single Node is its own majority")
	}
	a.mu.Lock()
	a.compare(nodeB, status{Epoch: a.m.Epoch, Applied: 64, Hashes: map[uint64][32]byte{a.m.Applied: {1}}})
	a.hashes[a.m.Applied] = [32]byte{2}
	a.compare(nodeB, status{Epoch: a.m.Epoch, Applied: 64, Hashes: map[uint64][32]byte{a.m.Applied: {1}}})
	a.mu.Unlock()
	if a.Fresh() {
		t.Fatal("a Node whose state differs from a peer's still widens")
	}
}

// A failed store stops the Node: it answers no write until restarted.
func TestStoreFailureStops(t *testing.T) {
	n := threeMembers(t, false)
	n.nodes[nodeA].cfg.Store.(*memStore).fail = true
	n.mustPut(nodeB, "k", "v")
	n.run(2 * time.Second)
	if _, err := n.nodes[nodeA].Commit(context.Background(), put("x", "y")); !errors.Is(err, ErrStopped) {
		t.Fatalf("a Node whose store failed: %v", err)
	}
	n.nodes[nodeA].cfg.Store.(*memStore).fail = false
	n.crash(nodeA)
	n.restart(nodeA)
	n.until(time.Minute, "it catches up after restart", func() bool { return n.value(nodeA, "k") == "v" })
}
