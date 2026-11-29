package app

import (
	"testing"
	"time"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func userItem(id string, at int64) *apppb.Item {
	return &apppb.Item{Id: id, AtMs: at, Kind: &apppb.Item_User{User: &apppb.UserMessage{Text: id}}}
}

func agentItem(id string, at int64) *apppb.Item {
	return &apppb.Item{Id: id, AtMs: at, Kind: &apppb.Item_Agent{Agent: &apppb.AgentMessage{Text: id}}}
}

func usageItem(id string, cost float64) *apppb.Item {
	return &apppb.Item{Id: id, Kind: &apppb.Item_Usage{Usage: &apppb.Usage{Input: 10, Output: 1, Model: "m", Priced: true, Cost: cost}}}
}

// scan steps items through a scan of a transcript in which the Node ran
// nodes, and returns the turns found, by id, as they last stood.
func scan(steers bool, nodes []nodeTurn, items ...*apppb.Item) (map[string]*apppb.Turn, *scanning) {
	k := &scanning{state: &apppb.TurnScan{}, turns: nodeTurnLog{node: map[string]nodeTurn{}}, steers: steers}
	for _, n := range nodes {
		k.turns.node[n.id] = n
	}
	found := map[string]*apppb.Turn{}
	for o, it := range items {
		for _, r := range k.step(uint64(o), it, nil, k.turns.under(nil)) {
			found[r.GetId()] = r
		}
	}
	return found, k
}

// Turns run outside the Node are found from each user's message to the
// next, each request counted once; the last stays open, and one its user
// stopped says so.
func TestScanFindsTurnsTheNodeDidNotRun(t *testing.T) {
	interrupted := &apppb.Item{Id: "i", AtMs: 25, Kind: &apppb.Item_Interruption{Interruption: &apppb.Interruption{}}}
	found, _ := scan(false, nil,
		userItem("u0", 10), agentItem("a0", 12), usageItem("r1", 0.5), usageItem("r1", 0.5), usageItem("r2", 0.25),
		userItem("u5", 20), interrupted,
		userItem("u7", 30), agentItem("a8", 33),
	)
	first, second, last := found[externalID(0)], found[externalID(5)], found[externalID(7)]
	if first.GetEnd() != 5 || first.GetStartedMs() != 10 || first.GetEndedMs() != 12 ||
		first.GetOutcome().GetStatus() != apppb.TurnStatus_TURN_STATUS_COMPLETED ||
		first.GetUsage().GetRequests() != 2 || first.GetUsage().GetCost() != 0.75 || !first.GetExternal() {
		t.Fatalf("first turn %v", first)
	}
	if second.GetOutcome().GetStatus() != apppb.TurnStatus_TURN_STATUS_CANCELLED || second.GetEnd() != 7 {
		t.Fatalf("stopped turn %v", second)
	}
	if last.End != nil || last.GetOutcome() != nil || last.GetEndedMs() != 33 || len(found) != 3 {
		t.Fatalf("last turn %v of %d", last, len(found))
	}
}

// A turn the Node ran is its own, from where it says it started, whether
// a user's message starts it or the agent began it on its own; a user's
// message within one Codex runs steers it.
func TestScanLeavesTheNodesTurnsToThem(t *testing.T) {
	end := uint64(4)
	nodes := []nodeTurn{{id: "n1", start: 0, end: &end}, {id: "n2", start: 6, unfinished: true}}
	items := []*apppb.Item{
		userItem("u0", 1), agentItem("a1", 2), usageItem("r", 1), userItem("u3", 3),
		userItem("u4", 4), agentItem("news", 5),
		agentItem("w6", 6), userItem("steer", 7),
	}
	found, k := scan(true, nodes, items...)
	if len(found) != 1 || found[externalID(4)].GetEnd() != 6 || found[externalID(4)].GetUsage() != nil {
		t.Fatalf("found %v", found)
	}
	if k.state.GetOwner() != "n2" {
		t.Fatalf("ends with %q", k.state.GetOwner())
	}
	if found, _ := scan(false, nodes, items...); len(found) != 3 || found[externalID(3)] == nil || found[externalID(7)] == nil {
		t.Fatalf("without steers found %v", found)
	}
}

// The Node records what it found of a transcript as it grows, beside its
// own turns, and takes up where it left off.
func TestScannedTurnsAreRecorded(t *testing.T) {
	f := newFixture(t)
	create(f)
	f.must("session.send", send("hello"))
	f.started("hello")
	f.agent.release <- nil
	f.waitIdle(sid)
	ref := SessionRef{ID: sid}
	for _, l := range [][2]string{{"user", "from a terminal"}, {"agent", "done there"}} {
		if err := f.agent.write(ref, l[0], l[1], l[1]); err != nil {
			t.Fatal(err)
		}
	}
	external := func() []*apppb.Turn {
		var out []*apppb.Turn
		page, err := f.srv.Read(f.ctx, turnsOf(sid), 0, 64, 1<<20)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range page.Rows {
			r := &apppb.Turn{}
			if !e.Deleted && proto.Unmarshal(e.Data, r) == nil && r.GetExternal() {
				out = append(out, r)
			}
		}
		return out
	}
	await := func(want func([]*apppb.Turn) bool) []*apppb.Turn {
		deadline := time.Now().Add(5 * time.Second)
		for {
			got := external()
			if want(got) {
				return got
			}
			if time.Now().After(deadline) {
				t.Fatalf("found %v", got)
			}
			f.app.pokeScan()
			time.Sleep(20 * time.Millisecond)
		}
	}
	first := await(func(got []*apppb.Turn) bool { return len(got) == 1 && got[0].End == nil })[0]
	if r := f.turnRecord(sid); first.GetStart() < r.GetEnd() {
		t.Fatalf("found %v within the Node's own %v", first, r)
	}

	f.stop()
	f.restart()
	if err := f.agent.write(ref, "user", "again", "again"); err != nil {
		t.Fatal(err)
	}
	await(func(got []*apppb.Turn) bool {
		return len(got) == 2 && got[0].GetEnd() == got[1].GetStart() &&
			got[0].GetOutcome().GetStatus() == apppb.TurnStatus_TURN_STATUS_COMPLETED
	})
	var st apppb.TurnScan
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		b, _, err := tx.Get(turnScans, sid)
		if err != nil {
			return err
		}
		return proto.Unmarshal(b, &st)
	}); err != nil {
		t.Fatal(err)
	}
	if st.GetScanned() != first.GetStart()+3 {
		t.Fatalf("scanned through %d", st.GetScanned())
	}
}
