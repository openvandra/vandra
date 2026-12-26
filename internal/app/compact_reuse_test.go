package app

import (
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/apppb"
)

func TestIdleCompactKeepsDistinctBoundaries(t *testing.T) {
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
	if code != 200 || out["state"] != "queued" || out["position"] != float64(4) || out["joined"] == true {
		t.Fatalf("unexpected reuse %d %v", code, out)
	}
	if got := f.queue(sid); queueKinds(got) != "before,<compact>,after,<compact>" || got[1].Id != id || g.calls.Load() != 0 {
		t.Fatalf("changed boundary %v", got)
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
			f.must("session.compact", urgentCompact())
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
			f.must("session.compact", urgentCompact())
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

func TestNormalCompactionDoesNotJoinDifferentInstructions(t *testing.T) {
	f := newFixtureWith(t, func(g *gate) Agent { return instructedGate{&compactGate{gate: g}} })
	create(f)
	setCompactSession(f, func(s *apppb.Session) { s.Native = "native" })
	f.stop()
	f.must("session.send", send("first"))
	f.must("session.compact", compactNow())
	f.must("session.compact", &apppb.CompactSession{SessionId: sid, Instructions: "different"})
	if len(f.queue(sid)) != 2 {
		t.Fatal("lost distinct instructions")
	}
}
