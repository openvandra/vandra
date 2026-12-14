package app

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func TestNormalCompactBarriers(t *testing.T) {
	f, g := newCompactFixture(t)
	token, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_CONTROL, networkScope(), time.Hour)
	f.must("session.send", send("working"))
	f.started("working")
	for _, text := range []string{"a", "/compact", "b", "/compact"} {
		f.must("session.send", send(text))
	}
	f.must("session.send", &apppb.SendMessage{SessionId: sid, Text: "steer", Steer: true})
	f.must("turn.cancel", &apppb.CancelTurn{SessionId: sid})
	f.waitIdle(sid)
	f.must("session.send", send("new"))
	q := f.queue(sid)
	if got := queueKinds(q); got != "a,<compact>,b,<compact>,steer,new" {
		t.Fatal(got)
	}
	for _, i := range []int{1, 2, 3, 5} {
		out := runQueued(f, token, q[i].Id)
		if out["deferred"] != true || out["originalPosition"] != float64(i+1) || out["reason"] != "compaction_order" {
			t.Fatalf("run %v", out)
		}
	}
	code, out := f.api(loopback, token, "queue.reorder", fmt.Sprintf(`{"session":"%s","ids":[%d,%d,%d,%d,%d,%d]}`, sid, q[1].Id, q[0].Id, q[2].Id, q[3].Id, q[4].Id, q[5].Id))
	if code != 200 || out["deferred"] != true {
		t.Fatalf("reorder %d %v", code, out)
	}
	runQueued(f, token, q[0].Id)
	for _, text := range []string{"a", "compact", "b", "compact", "steer", "new"} {
		f.started(text)
		if f.session(sid).CompactedBefore != (text == "b" || text == "steer") {
			t.Fatalf("previous compact before %s", text)
		}
		g.release <- nil
	}
	f.waitIdle(sid)
}

func TestUrgentCompactDecisionAcrossRestart(t *testing.T) {
	f, g := newCompactFixture(t)
	f.stop()
	token, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_CONTROL, networkScope(), time.Hour)
	f.must("session.send", send("working"))
	f.must("session.send", send("earlier"))
	f.must("session.compact", compactNow())
	w := f.mcp(loopback, token, `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"session_compact","arguments":{"session":"`+sid+`","priority":"urgent"}}}`)
	if w.Code != 200 || strings.Contains(w.Body.String(), `"isError":true`) {
		t.Fatal(w.Body)
	}
	f.must("session.send", send("later"))
	checkCompactJoin(t, f, token, "queued", float64(3))
	status := listSessions(t, f.app, 1).Sessions[0].Compactions
	if status.GetCount() != 2 || status.Pending[0].Position != 2 || status.Pending[0].Priority != "normal" || status.Pending[0].TriggerSource != "user" || status.Pending[1].Position != 3 || status.Pending[1].TriggerSource != "token" || status.Pending[1].Priority != "urgent" {
		t.Fatal(status)
	}
	f.must("turn.cancel", &apppb.CancelTurn{SessionId: sid})
	selected := f.starting(sid)
	if selected.GetDecisionId() == "" || selected.Id != status.Pending[1].QueueId {
		t.Fatal(selected)
	}
	f.restart()
	f.started("compact")
	runQueued(f, token, selected.Id)
	g.release <- nil
	f.waitIdle(sid)
	events, _ := f.feed(nil)
	var decisions, starts, ends int
	for _, e := range events {
		if d := e.GetQueueDecision(); d != nil {
			decisions++
			if d.DecisionId != selected.DecisionId || d.QueueId != selected.Id || d.OriginalPosition != 3 || d.Reason != "urgent" || d.TriggerSource != "token" || d.Entry != "cancel_compact" {
				t.Fatal(d)
			}
		}
		if e.GetTurnStarted().GetDecisionId() == selected.DecisionId {
			starts++
		}
		if e.GetTurnEnded().GetDecisionId() == selected.DecisionId {
			ends++
		}
	}
	if decisions != 1 || starts != 1 || ends != 1 || queueKinds(f.queue(sid)) != "earlier,<compact>,later" {
		t.Fatalf("events %d/%d/%d", decisions, starts, ends)
	}
}

func TestOwnerCompactOverride(t *testing.T) {
	for _, method := range []string{"run", "reorder"} {
		t.Run(method, func(t *testing.T) {
			f, _ := newCompactFixture(t)
			f.stop()
			f.must("session.send", send("working"))
			f.must("session.send", send("before"))
			f.must("session.compact", compactNow())
			f.must("turn.cancel", &apppb.CancelTurn{SessionId: sid})
			q := f.queue(sid)
			if method == "reorder" {
				for range 2 {
					f.must("queue.reorder", &apppb.ReorderQueue{SessionId: sid, Ids: []int64{q[1].Id, q[0].Id}})
				}
			}
			for range 2 {
				f.must("queue.remove", &apppb.Unqueue{SessionId: sid, Id: q[1].Id, Run: true})
			}
			events, _ := f.feed(nil)
			count := 0
			for _, e := range events {
				if d := e.GetQueueDecision(); d != nil {
					count++
					if d.Entry != method || d.Reason != "owner_override" || d.OriginalPosition != 2 || d.DecisionId != f.starting(sid).DecisionId {
						t.Fatal(d)
					}
				}
			}
			if count != 1 {
				t.Fatalf("decisions %d", count)
			}
		})
	}
}

type compactWaker struct{ *wakes }

func (w compactWaker) Compact(ctx context.Context, s SessionRef, out Output) error {
	return (&compactGate{gate: w.gate}).Compact(ctx, s, out)
}

func TestWokenCompactOrder(t *testing.T) {
	for _, mode := range []string{"normal", "urgent", "disabled"} {
		t.Run(mode, func(t *testing.T) {
			w := &wakes{}
			f := newFixtureWith(t, func(g *gate) Agent { w.gate = g; return compactWaker{w} })
			create(f)
			setCompactSession(f, func(s *apppb.Session) { s.Native = "native" })
			w.wake()
			f.started("woken")
			f.must("session.send", send("waiting"))
			if mode == "normal" {
				f.must("session.compact", compactNow())
			} else {
				f.must("session.compact", urgentCompact())
			}
			if mode == "disabled" {
				f.must("node.compactPolicy", &apppb.CompactPolicy{Enabled: proto.Bool(false)})
			}
			f.agent.release <- nil
			order := []string{"waiting", "compact"}
			if mode == "urgent" {
				order = []string{"compact", "waiting"}
			}
			for _, text := range order {
				f.started(text)
				f.agent.release <- nil
			}
			f.waitIdle(sid)
		})
	}
}

type refusingCompactSteer struct{ *compactGate }

func (g refusingCompactSteer) Steer(ctx context.Context, _ SessionRef, _ Prompt) error {
	g.started <- "steering"
	<-ctx.Done()
	return ctx.Err()
}

func TestRestoreSteerBeforeLaterNormalCompact(t *testing.T) {
	f := newFixtureWith(t, func(g *gate) Agent { return refusingCompactSteer{&compactGate{gate: g}} })
	create(f)
	setCompactSession(f, func(s *apppb.Session) { s.Native = "native" })
	f.must("session.send", send("first"))
	f.started("first")
	f.must("session.send", send("a"))
	f.must("session.send", send("b"))
	f.must("queue.remove", &apppb.Unqueue{SessionId: sid, Run: true, Id: f.queue(sid)[1].Id})
	f.started("steering")
	f.must("session.compact", compactNow())
	f.agent.release <- nil
	for _, text := range []string{"a", "b", "compact"} {
		f.started(text)
		f.agent.release <- nil
	}
	f.waitIdle(sid)
}

func TestIdleNormalCompactStartsItsPredecessor(t *testing.T) {
	f, g := newCompactFixture(t)
	f.must("session.send", send("working"))
	f.started("working")
	f.must("session.send", send("before"))
	g.release <- fmt.Errorf("failed")
	f.waitIdle(sid)
	f.must("session.compact", compactNow())
	f.started("before")
	if queueKinds(f.queue(sid)) != "<compact>" {
		t.Fatal("missing normal compaction")
	}
	g.release <- nil
	f.started("compact")
	g.release <- nil
	f.waitIdle(sid)
}

func TestCompactStatusOmitsInstructions(t *testing.T) {
	f := newFixtureWith(t, func(g *gate) Agent { return instructedGate{&compactGate{gate: g}} })
	create(f)
	setCompactSession(f, func(s *apppb.Session) { s.Native = "native" })
	f.stop()
	f.must("session.send", send("working"))
	f.must("session.send", send("before"))
	f.reject("invalid", "session.compact", &apppb.CompactSession{SessionId: sid, Priority: "fast"})
	const guidance = "synthetic private instructions"
	f.must("session.compact", &apppb.CompactSession{SessionId: sid, Instructions: guidance})
	rows, err := f.app.sessionsTool(f.ctx, sid, []byte(`{"scope":"node"}`))
	if err != nil || strings.Contains(rows, guidance) || !strings.Contains(rows, `"priority":"normal"`) || !strings.Contains(rows, `"position":2`) {
		t.Fatalf("session list %s %v", rows, err)
	}
	f.must("queue.remove", &apppb.Unqueue{SessionId: sid, Id: f.queue(sid)[0].Id})
	events, _ := f.feed(nil)
	var positions []uint32
	for _, e := range events {
		if s := e.GetSessionStatus().GetCompactions(); s.GetCount() > 0 {
			if strings.Contains(s.String(), guidance) {
				t.Fatal("instructions in status")
			}
			positions = append(positions, s.Pending[0].Position)
		}
	}
	if fmt.Sprint(positions) != "[2 1]" {
		t.Fatalf("positions %v", positions)
	}
}

func TestDisabledUrgentCompactKeepsPauseAndJoin(t *testing.T) {
	f, _ := newCompactFixture(t)
	f.stop()
	f.must("session.update", &apppb.UpdateSession{SessionId: sid, CompactPriority: proto.String("off")})
	f.must("session.send", send("working"))
	f.must("session.send", send("before"))
	f.must("session.compact", urgentCompact())
	f.must("session.send", send("after"))
	f.must("turn.cancel", &apppb.CancelTurn{SessionId: sid})
	f.must("session.compact", urgentCompact())
	if f.starting(sid) != nil || queueKinds(f.queue(sid)) != "before,<compact>,after" {
		t.Fatal("disabled promotion bypassed FIFO or lost deduplication")
	}
	f.must("session.update", &apppb.UpdateSession{SessionId: sid, CompactPriority: proto.String("on")})
	f.must("session.send", send("new"))
	if m := f.starting(sid); m.GetStartReason() != apppb.StartReason_START_REASON_IDLE_COMPACT || m.GetDecisionId() == "" || !m.KeepQueuePaused {
		t.Fatal(m)
	}
}

func TestBusyOwnerOverridePinsNextTurnAcrossRestart(t *testing.T) {
	for _, method := range []string{"run", "reorder", "run-head"} {
		t.Run(method, func(t *testing.T) {
			f, g := newCompactFixture(t)
			f.stop()
			f.must("session.send", send("working"))
			if method == "run-head" {
				f.must("session.send", send("chosen"))
			}
			f.must("session.compact", urgentCompact())
			if method != "run-head" {
				f.must("session.send", send("chosen"))
			}
			f.must("session.send", send("later"))
			q := f.queue(sid)
			id := q[1].Id
			if method == "run-head" {
				id = q[0].Id
			}
			for range 2 {
				if method == "reorder" {
					f.must("queue.reorder", &apppb.ReorderQueue{SessionId: sid, Ids: []int64{id, q[0].Id, q[2].Id}})
				} else {
					f.must("queue.remove", &apppb.Unqueue{SessionId: sid, Run: true, Id: id})
				}
			}
			chosen := f.queue(sid)[0]
			if chosen.Id != id || chosen.DecisionId == "" {
				t.Fatal(chosen)
			}
			f.restart()
			for _, text := range []string{"working", "chosen", "compact", "later"} {
				f.started(text)
				g.release <- nil
			}
			f.waitIdle(sid)
			events, _ := f.feed(nil)
			decisions := 0
			for _, e := range events {
				if d := e.GetQueueDecision(); d != nil {
					decisions++
					if d.Reason != "owner_override" || d.QueueId != id || d.DecisionId != chosen.DecisionId {
						t.Fatal(d)
					}
				}
			}
			if decisions != 1 || f.turn(2).DecisionId != chosen.DecisionId || f.turn(3).DecisionId != "" {
				t.Fatalf("decisions %d, turns %v %v", decisions, f.turn(2), f.turn(3))
			}
		})
	}
}
