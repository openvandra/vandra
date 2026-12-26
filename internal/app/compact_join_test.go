package app

import (
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/apppb"
)

func checkCompactJoin(t *testing.T, f *fixture, token, state string, position any) {
	t.Helper()
	type reply struct {
		code int
		out  map[string]any
	}
	start := make(chan struct{})
	replies := make(chan reply, 2)
	for range 2 {
		go func() {
			<-start
			code, out := f.api(loopback, token, "session.compact", `{"session":"`+sid+`","priority":"urgent"}`)
			replies <- reply{code, out}
		}()
	}
	close(start)
	for range 2 {
		r := <-replies
		if r.code != 200 || r.out["state"] != state || r.out["joined"] != true || r.out["position"] != position {
			t.Errorf("join %d %v", r.code, r.out)
		}
	}
}

func TestPausedCompactJoinsStartingAndRunningWithWaitingMessage(t *testing.T) {
	for _, path := range []string{"cancel", "late"} {
		t.Run(path, func(t *testing.T) {
			f, g := newCompactFixture(t)
			token, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_CONTROL, networkScope(), time.Hour)
			f.stop()
			f.must("session.send", send("first"))
			f.must("session.compact", urgentCompact())
			if path != "late" {
				f.must("session.send", send("waiting"))
			}
			f.must("turn.cancel", &apppb.CancelTurn{SessionId: sid})
			if path == "late" {
				f.must("session.send", send("waiting"))
			}
			checkCompactJoin(t, f, token, "started", nil)
			f.restart()
			f.started("compact")
			checkCompactJoin(t, f, token, "started", nil)
			g.release <- nil
			f.waitIdle(sid)
			if got := queueKinds(f.queue(sid)); got != "waiting" || g.calls.Load() != 1 {
				t.Fatalf("queue %q, calls %d", got, g.calls.Load())
			}
		})
	}
}

func TestCompactJoinsHeadWhileCancelling(t *testing.T) {
	f := newFixtureWith(t, func(g *gate) Agent { return &completingGate{&compactGate{gate: g}} })
	create(f)
	setCompactSession(f, func(s *apppb.Session) { s.Native = "native" })
	token, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_CONTROL, networkScope(), time.Hour)
	f.must("session.send", send("first"))
	f.started("first")
	f.must("session.compact", urgentCompact())
	f.must("session.send", send("waiting"))
	f.must("turn.cancel", &apppb.CancelTurn{SessionId: sid})
	f.started("cancel seen")
	checkCompactJoin(t, f, token, "queued", float64(1))
	f.agent.release <- nil
	f.started("compact")
	f.agent.release <- nil
	f.waitIdle(sid)
	if got := queueKinds(f.queue(sid)); got != "waiting" || f.session(sid).Turns != 2 {
		t.Fatalf("queue %q, turns %d", got, f.session(sid).Turns)
	}
}

func TestUnpausedCompactKeepsInterveningContext(t *testing.T) {
	f, g := newCompactFixture(t)
	f.must("session.compact", compactNow())
	f.started("compact")
	f.must("session.send", send("new context"))
	f.must("session.compact", compactNow())
	g.release <- nil
	f.started("new context")
	g.release <- nil
	f.started("compact")
	g.release <- nil
	f.waitIdle(sid)
	if g.calls.Load() != 2 {
		t.Fatalf("calls %d", g.calls.Load())
	}
}

func TestRunningUrgentCompactWithWaitingMessages(t *testing.T) {
	for _, mode := range []string{"on", "off"} {
		t.Run(mode, func(t *testing.T) {
			f, g := newCompactFixture(t)
			token, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_CONTROL, networkScope(), time.Hour)
			f.must("session.update", &apppb.UpdateSession{SessionId: sid, CompactPriority: &mode})
			f.stop()
			f.must("session.compact", urgentCompact())
			f.must("session.send", send("a"))
			f.must("session.send", send("b"))
			if mode == "on" {
				checkCompactJoin(t, f, token, "started", nil)
			}
			f.restart()
			f.started("compact")
			want := []string{"a", "b"}
			if mode == "on" {
				checkCompactJoin(t, f, token, "started", nil)
			} else {
				f.must("session.compact", urgentCompact())
				checkCompactJoin(t, f, token, "queued", float64(3))
				want = append(want, "compact")
			}
			for _, text := range want {
				g.release <- nil
				f.started(text)
			}
			g.release <- nil
			f.waitIdle(sid)
			if int(g.calls.Load()) != len(want)-1 {
				t.Fatal("wrong number of compactions")
			}
		})
	}
}

func TestNormalCompactReceiptsAndInstructionsKeepPosition(t *testing.T) {
	f := newFixtureWith(t, func(g *gate) Agent { return instructedGate{&compactGate{gate: g}} })
	create(f)
	setCompactSession(f, func(s *apppb.Session) { s.Native = "native" })
	token, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_CONTROL, networkScope(), time.Hour)
	f.stop()
	f.must("session.compact", compactNow())
	f.must("session.send", &apppb.SendMessage{SessionId: sid, Text: "/compact", SentId: sentFirst})
	for _, joined := range []bool{false, true} {
		code, out := f.api(loopback, token, "session.compact", `{"session":"`+sid+`","instructions":"keep decisions"}`)
		if code != 200 || out["state"] != "queued" || out["position"] != float64(2) || (out["joined"] == true) != joined {
			t.Fatalf("position %d %v", code, out)
		}
	}
	if q := f.queue(sid); len(q) != 2 || q[0].SentId != sentFirst {
		t.Fatal(q)
	}
}
