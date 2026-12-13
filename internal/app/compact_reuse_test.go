package app

import (
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
)

func TestIdleCompactReusesQueuedInstructions(t *testing.T) {
	var g *compactGate
	f := newFixtureWith(t, func(base *gate) Agent {
		g = &compactGate{gate: base}
		return instructedGate{g}
	})
	create(f)
	setCompactSession(f, func(s *apppb.Session) { s.Native = "native" })
	token, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_CONTROL, networkScope(), time.Hour)
	f.must("session.send", send("first"))
	f.started("first")
	f.must("session.send", send("before"))
	f.must("session.compact", &apppb.CompactSession{SessionId: sid, Instructions: "keep decisions"})
	f.must("session.send", send("after"))
	f.must("turn.cancel", &apppb.CancelTurn{SessionId: sid})
	f.waitIdle(sid)
	id := f.queue(sid)[1].Id
	code, out := f.api(loopback, token, "session.compact", `{"session":"`+sid+`","instructions":"  keep decisions  "}`)
	if code != 200 || out["state"] != "started" || out["joined"] != true || out["reusedId"] != strconv.FormatInt(id, 10) || out["position"] != nil {
		t.Fatalf("reuse %d %v", code, out)
	}
	f.started("keep decisions")
	f.started("compact")
	if result := runQueued(f, token, id); result["alreadyStarted"] != true {
		t.Fatalf("fallback %v", result)
	}
	if r := f.turn(2); r.CompactQueueId != id || r.StartReason != apppb.StartReason_START_REASON_IDLE_COMPACT || r.ViaToken != nil {
		t.Fatalf("wrong source %v", r)
	}
	g.release <- nil
	f.waitIdle(sid)
	if got := queueKinds(f.queue(sid)); got != "before,after" || g.calls.Load() != 1 {
		t.Fatalf("queue %q, calls %d", got, g.calls.Load())
	}
}

func TestIdleCompactDoesNotReuseDifferentInstructions(t *testing.T) {
	for _, queued := range []bool{false, true} {
		t.Run("matchingTail="+strconv.FormatBool(queued), func(t *testing.T) {
			checkDifferentHead(t, queued)
		})
	}
}

func checkDifferentHead(t *testing.T, queued bool) {
	f := newFixtureWith(t, func(g *gate) Agent { return instructedGate{&compactGate{gate: g}} })
	create(f)
	setCompactSession(f, func(s *apppb.Session) { s.Native = "native" })
	token, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_CONTROL, networkScope(), time.Hour)
	f.must("session.send", send("first"))
	f.started("first")
	f.must("session.compact", &apppb.CompactSession{SessionId: sid, Instructions: "original"})
	f.must("session.send", send("between"))
	if queued {
		f.must("session.compact", &apppb.CompactSession{SessionId: sid, Instructions: "different"})
	}
	f.agent.release <- errors.New("failed")
	f.waitIdle(sid)
	id := f.queue(sid)[0].Id
	for _, joined := range []bool{queued, true} {
		code, out := f.api(loopback, token, "session.compact", `{"session":"`+sid+`","instructions":"different"}`)
		if code != 200 || out["state"] != "queued" || out["position"] != float64(2) || (out["joined"] == true) != joined || out["reusedId"] != nil {
			t.Fatalf("queue %d %v", code, out)
		}
	}
	f.started("original")
	f.started("compact")
	if f.turn(2).CompactQueueId != id {
		t.Fatal("original head was replaced")
	}
	if q := f.queue(sid); queueKinds(q) != "between,<compact>" || q[1].GetCommand().GetCompact().GetInstructions() != "different" {
		t.Fatalf("queue %v", q)
	}
	f.agent.release <- nil
	f.started("between")
	f.agent.release <- nil
	f.started("different")
	f.started("compact")
	f.agent.release <- nil
	f.waitIdle(sid)
}

func TestCancelAndRunShareOneCompactionWithManualRequest(t *testing.T) {
	for _, first := range []string{"cancel", "run", "compact"} {
		t.Run(first, func(t *testing.T) {
			f, g := newCompactFixture(t)
			f.stop()
			f.must("session.send", send("first"))
			f.must("session.compact", compactNow())
			id := f.queue(sid)[0].Id
			run := &apppb.Unqueue{SessionId: sid, Id: id, Run: true}
			if first == "cancel" {
				f.must("turn.cancel", &apppb.CancelTurn{SessionId: sid})
			} else {
				f.start()
				f.started("first")
				g.release <- errors.New("failed")
				f.waitIdle(sid)
				f.stop()
				if first == "run" {
					f.must("queue.remove", run)
				}
			}
			f.must("session.compact", compactNow())
			f.must("queue.remove", run)
			if got := f.starting(sid); got.GetId() != id || len(f.queue(sid)) != 0 {
				t.Fatalf("starting %v, queue %v", got, f.queue(sid))
			}
			f.restart()
			f.started("compact")
			g.release <- nil
			f.waitIdle(sid)
			if g.calls.Load() != 1 || len(f.queue(sid)) != 0 {
				t.Fatalf("calls %d queue %v", g.calls.Load(), f.queue(sid))
			}
		})
	}
}

func TestIdleCompactChecksCallerBeforeReusing(t *testing.T) {
	f, _ := newCompactFixture(t)
	f.stop()
	f.must("session.send", send("first"))
	f.must("session.send", send("waiting"))
	f.must("session.compact", compactNow())
	f.must("turn.cancel", &apppb.CancelTurn{SessionId: sid})
	f.restrict()
	f.reject("forbidden", "session.compact", compactNow())
	if got := queueKinds(f.queue(sid)); got != "waiting,<compact>" || f.starting(sid) != nil {
		t.Fatalf("refused reuse changed queue %q", got)
	}
}

func TestIdleCompactRejectsConflictingSoleHeadBeforeStart(t *testing.T) {
	f := newFixtureWith(t, func(g *gate) Agent { return instructedGate{&compactGate{gate: g}} })
	create(f)
	setCompactSession(f, func(s *apppb.Session) { s.Native = "native" })
	f.must("session.send", send("first"))
	f.started("first")
	f.must("session.compact", compactNow())
	f.agent.release <- errors.New("failed")
	f.waitIdle(sid)
	f.stop()
	delete(f.app.dirty, sid)
	for _, err := range []error{
		f.do("session.compact", &apppb.CompactSession{SessionId: sid, Instructions: "different"}),
		f.do("session.send", &apppb.SendMessage{SessionId: sid, Text: "/compact", SentId: sentFirst}),
	} {
		var rejection *state.Rejection
		if !errors.As(err, &rejection) || rejection.Code != "busy" || rejection.Message != "a compaction is already queued" {
			t.Fatalf("unexpected rejection %v", err)
		}
	}
	if _, touched := f.app.dirty[sid]; touched || f.starting(sid) != nil || queueKinds(f.queue(sid)) != "<compact>" {
		t.Fatal("conflicting request scheduled a start")
	}
}
