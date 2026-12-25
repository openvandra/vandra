package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/apppb"
)

func urgentCompact() *apppb.CompactSession {
	return &apppb.CompactSession{SessionId: sid, Priority: "urgent"}
}

func runQueued(f *fixture, token string, id int64) map[string]any {
	f.t.Helper()
	code, out := f.api(loopback, token, "queue.remove", fmt.Sprintf(`{"session":"%s","id":%d,"run":true}`, sid, id))
	if code != 200 {
		f.t.Fatalf("run %d: %d %v", id, code, out)
	}
	return out
}

func TestCancelCompactsOnceAndPauses(t *testing.T) {
	f, g := newCompactFixture(t)
	token, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_MESSAGE, networkScope(), time.Hour)
	f.must("session.send", send("first"))
	f.started("first")
	f.must("session.send", send("waiting"))
	f.must("session.compact", urgentCompact())
	entries := f.queue(sid)
	id := entries[1].Id
	f.must("queue.reorder", &apppb.ReorderQueue{SessionId: sid, Ids: []int64{id, entries[0].Id}})
	f.must("turn.cancel", &apppb.CancelTurn{SessionId: sid})
	runQueued(f, token, id)
	f.started("compact")
	if out := runQueued(f, token, id); out["alreadyStarted"] != true {
		t.Fatalf("fallback: %v", out)
	}
	if out := runQueued(f, token, entries[0].Id); out["deferred"] != true || out["position"] != float64(1) {
		t.Fatalf("deferred: %v", out)
	}
	g.release <- nil
	f.waitIdle(sid)
	if got := queueOf(f.queue(sid)); got != "waiting" || g.calls.Load() != 1 || f.turn(2).StartReason != apppb.StartReason_START_REASON_CANCEL_COMPACT {
		t.Fatalf("queue %q, calls %d, turn %v", got, g.calls.Load(), f.turn(2))
	}
	events, _ := f.feed(nil)
	var started, ended bool
	for _, e := range events {
		if r := e.GetTurnStarted(); r.GetTurn() == turnID(2) {
			started = r.StartReason == apppb.StartReason_START_REASON_CANCEL_COMPACT
		}
		if r := e.GetTurnEnded(); r.GetTurn() == turnID(2) {
			ended = !r.Continues && r.StartReason == apppb.StartReason_START_REASON_CANCEL_COMPACT
		}
	}
	if !started || !ended {
		t.Fatalf("events: %v", events)
	}
}

func TestCancelBeforeHandoverPreservesCompactionAcrossRestart(t *testing.T) {
	f, g := newCompactFixture(t)
	f.stop()
	f.must("session.send", send("first"))
	f.must("session.send", &apppb.SendMessage{SessionId: sid, Text: "unsent", Steer: true})
	f.must("session.compact", urgentCompact())
	f.must("session.send", send("later"))
	id := f.queue(sid)[0].Id
	f.must("turn.cancel", &apppb.CancelTurn{SessionId: sid})
	f.must("queue.remove", &apppb.Unqueue{SessionId: sid, Id: id, Run: true})
	if m := f.starting(sid); m.GetId() != id || m.GetStartReason() != apppb.StartReason_START_REASON_CANCEL_COMPACT {
		t.Fatalf("starting %v", m)
	}
	f.restart()
	f.started("compact")
	g.release <- nil
	f.waitIdle(sid)
	if got := queueOf(f.queue(sid)); got != "unsent,later" || g.calls.Load() != 1 {
		t.Fatalf("queue %q, calls %d", got, g.calls.Load())
	}
}

func TestIdleCompactionPrecedesNewWork(t *testing.T) {
	for _, action := range []string{"token", "run", "head", "join"} {
		t.Run(action, func(t *testing.T) {
			f, g := newCompactFixture(t)
			token, kept := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_CONTROL, networkScope(), time.Hour)
			f.must("session.send", send("first"))
			f.started("first")
			f.must("session.compact", urgentCompact())
			f.must("session.send", send("a"))
			f.must("session.send", send("b"))
			g.release <- errors.New("failed")
			f.waitIdle(sid)
			q := f.queue(sid)
			want := "a,b,token"
			reason := apppb.StartReason_START_REASON_IDLE_COMPACT
			switch action {
			case "token":
				if code, out := f.api(loopback, token, "session.send", `{"session":"`+sid+`","text":"token"}`); code != 200 {
					t.Fatalf("send %d %v", code, out)
				}
				if got := f.queue(sid)[2].GetViaToken().GetId(); got != kept.Id {
					t.Fatalf("token id %q", got)
				}
			case "run":
				out := runQueued(f, token, q[2].Id)
				if out["deferred"] != true || out["position"] != float64(2) || out["originalPosition"] != float64(3) {
					t.Fatalf("run %v", out)
				}
				want = "a,b"
			case "head":
				runQueued(f, token, q[0].Id)
				reason = apppb.StartReason_START_REASON_RUN
				want = "a,b"
			case "join":
				code, out := f.api(loopback, token, "session.compact", `{"session":"`+sid+`","priority":"urgent"}`)
				if code != 200 || out["state"] != "started" || out["joined"] != true || out["reusedId"] != fmt.Sprint(q[0].Id) {
					t.Fatalf("reuse %d %v", code, out)
				}
				want = "a,b"
			}
			f.started("compact")
			if r := f.turn(2); r.StartReason != reason {
				t.Fatalf("turn %v", r)
			}
			if got := queueKinds(f.queue(sid)); got != want {
				t.Fatalf("queue %q", got)
			}
			// Failure alone did not pause the queue.
			g.release <- nil
			for _, text := range strings.Split(want, ",") {
				f.started(text)
				if f.turnRecord(sid).StartReason != apppb.StartReason_START_REASON_QUEUE {
					t.Fatal("missing queue reason")
				}
				g.release <- nil
			}
			f.waitIdle(sid)
			if len(f.queue(sid)) != 0 || g.calls.Load() != 1 {
				t.Fatalf("queue %v, calls %d", f.queue(sid), g.calls.Load())
			}
		})
	}
}

// The agent can report success after cancellation was committed.
type completingGate struct{ *compactGate }

func (g *completingGate) Turn(ctx context.Context, _ SessionRef, _ Prompt, _ Output) error {
	g.started <- "first"
	<-ctx.Done()
	g.started <- "cancel seen"
	select {
	case err := <-g.release:
		return err
	case <-time.After(4 * time.Second):
		return context.DeadlineExceeded
	}
}

func TestCancellingCompactionBarrier(t *testing.T) {
	f := newFixtureWith(t, func(g *gate) Agent { return &completingGate{&compactGate{gate: g}} })
	create(f)
	setCompactSession(f, func(s *apppb.Session) { s.Native = "native" })
	token, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_MESSAGE, networkScope(), time.Hour)
	f.must("session.send", send("first"))
	f.started("first")
	f.must("session.compact", urgentCompact())
	f.must("session.send", send("later"))
	f.must("session.send", &apppb.SendMessage{SessionId: sid, Text: "steer", Steer: true})
	f.must("turn.cancel", &apppb.CancelTurn{SessionId: sid})
	f.started("cancel seen")
	id := f.queue(sid)[2].Id
	out := runQueued(f, token, id)
	if out["position"] != float64(3) || out["deferred"] != true {
		t.Fatalf("run %v", out)
	}
	if code, out := f.api(loopback, token, "session.send", `{"session":"`+sid+`","text":"token","steer":true}`); code != 200 {
		t.Fatalf("send %d %v", code, out)
	}
	if got := queueKinds(f.queue(sid)); got != "<compact>,later,steer,token" {
		t.Fatalf("queue %q", got)
	}
	f.agent.release <- nil
	f.started("compact")
	f.agent.release <- nil
	f.waitIdle(sid)
	if f.turn(1).GetOutcome().GetStatus() != apppb.TurnStatus_TURN_STATUS_COMPLETED || queueKinds(f.queue(sid)) != "later,steer,token" {
		t.Fatalf("turn %v queue %v", f.turn(1), f.queue(sid))
	}
}

func TestPriorityCompactionStopsOnFailureOrCancellation(t *testing.T) {
	for _, action := range []string{"fail", "cancel", "reorder", "remove"} {
		t.Run(action, func(t *testing.T) {
			f, g := newCompactFixture(t)
			f.must("session.send", send("first"))
			f.started("first")
			if action == "reorder" {
				f.must("session.compact", compactNow())
			} else {
				f.must("session.compact", urgentCompact())
			}
			for range testQueueRoom.entries - 1 {
				f.must("session.send", send("later"))
			}
			f.reject("busy", "session.send", &apppb.SendMessage{SessionId: sid, Text: "overflow", Steer: true})
			q := f.queue(sid)
			switch action {
			case "reorder":
				ids := []int64{}
				for _, m := range q[1:] {
					ids = append(ids, m.Id)
				}
				f.must("queue.reorder", &apppb.ReorderQueue{SessionId: sid, Ids: append(ids, q[0].Id)})
			case "remove":
				f.must("queue.remove", &apppb.Unqueue{SessionId: sid, Id: q[0].Id})
			}
			f.must("turn.cancel", &apppb.CancelTurn{SessionId: sid})
			switch action {
			case "fail":
				f.started("compact")
				g.release <- errors.New("503 service unavailable")
			case "cancel":
				f.started("compact")
				f.must("turn.cancel", &apppb.CancelTurn{SessionId: sid})
			}
			f.waitIdle(sid)
			want := testQueueRoom.entries - 1
			if action == "reorder" {
				want++
			}
			if s := f.session(sid); s.Retry != nil || len(f.queue(sid)) != want || f.queue(sid)[0].Id != q[1].Id {
				t.Fatalf("session %v queue %v", s, f.queue(sid))
			}
		})
	}
}

func TestConcurrentSubmissionsCannotPassHeadCompaction(t *testing.T) {
	f, g := newCompactFixture(t)
	token, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_MESSAGE, networkScope(), time.Hour)
	f.must("session.send", send("first"))
	f.started("first")
	f.must("session.compact", urgentCompact())
	f.must("session.send", send("manual"))
	id := f.queue(sid)[1].Id
	start := make(chan struct{})
	done := make(chan error, 3)
	for _, call := range []func() error{
		func() error { return f.do("turn.cancel", &apppb.CancelTurn{SessionId: sid}) },
		func() error {
			code, out := f.api(loopback, token, "queue.remove", fmt.Sprintf(`{"session":"%s","id":%d,"run":true}`, sid, id))
			if code != 200 {
				return fmt.Errorf("run %v", out)
			}
			return nil
		},
		func() error {
			code, out := f.api(loopback, token, "session.send", `{"session":"`+sid+`","text":"token","steer":true}`)
			if code != 200 {
				return fmt.Errorf("send %d %v", code, out)
			}
			return nil
		},
	} {
		go func() { <-start; done <- call() }()
	}
	close(start)
	for range 3 {
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
	f.started("compact")
	g.release <- nil
	f.waitIdle(sid)
	if got := queueOf(f.queue(sid)); (got != "manual,token" && got != "token,manual") || len(g.steered) != 0 || g.calls.Load() != 1 || f.session(sid).Turns != 2 {
		t.Fatalf("queue %q, calls %d, steered %d", got, g.calls.Load(), len(g.steered))
	}
}

func TestCompactFallbackAfterCapabilityLoss(t *testing.T) {
	f, g := newCompactFixture(t)
	f.stop()
	token, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_CONTROL, networkScope(), time.Hour)
	f.must("session.send", send("first"))
	f.must("session.compact", urgentCompact())
	id := f.queue(sid)[0].Id
	f.must("turn.cancel", &apppb.CancelTurn{SessionId: sid})
	// The replacement agent cannot compact the selected entry.
	f.offered.Agent = f.agent
	f.restart()
	f.waitIdle(sid)
	if r := f.turn(1); !r.Compaction || r.CompactQueueId != id || r.Outcome.GetStatus() != apppb.TurnStatus_TURN_STATUS_FAILED {
		t.Fatalf("failed handover %v", r)
	}
	if out := runQueued(f, token, id); out["alreadyStarted"] != true || g.calls.Load() != 0 {
		t.Fatalf("fallback %v, calls %d", out, g.calls.Load())
	}
}

func TestCancelBeforeHandoverRespectsPendingStop(t *testing.T) {
	f, _ := newCompactFixture(t)
	f.stop()
	f.must("session.send", send("first"))
	f.must("session.compact", urgentCompact())
	if err := f.app.askStop(sid, stopAsk{}); err != nil {
		t.Fatal(err)
	}
	f.must("turn.cancel", &apppb.CancelTurn{SessionId: sid})
	if f.starting(sid) != nil || queueKinds(f.queue(sid)) != "<compact>" || f.session(sid).State != apppb.SessionState_SESSION_STATE_IDLE {
		t.Fatalf("unexpected start during stop: %v", f.starting(sid))
	}
}
