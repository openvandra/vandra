package app

import (
	"testing"
	"time"

	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

func TestSilentTurnIsStopped(t *testing.T) {
	f := newFixture(t)
	f.app.stall = 30 * time.Millisecond
	create(f)
	f.must("session.send", send("hello"))
	f.started("hello")
	f.waitIdle(sid)
	if got, want := f.lastTurn(sid), "TURN_STATUS_FAILED"+stalledMessage(30*time.Millisecond); got != want {
		t.Fatalf("last turn %s, want %s", got, want)
	}
	equal(t, f.live(sid))
}

func TestSignsOfLifeKeepATurnGoing(t *testing.T) {
	f := newFixture(t)
	f.app.stall = 50 * time.Millisecond
	create(f)
	f.must("session.send", send("beat"))
	f.started("beat")
	f.waitIdle(sid)
	if got := f.lastTurn(sid); got != "TURN_STATUS_COMPLETED" {
		t.Fatalf("last turn %s", got)
	}
}

func TestWaitingForTheUserIsNotSilence(t *testing.T) {
	const d = 100 * time.Millisecond
	f := newFixture(t)
	f.app.stall = d
	create(f)
	f.must("session.send", send("ask then wait"))
	f.started("ask then wait")
	r := f.pending()
	time.Sleep(3 * d)
	if s := f.session(sid).GetState(); s != apppb.SessionState_SESSION_STATE_RUNNING {
		t.Fatalf("session %v while waiting for the user", s)
	}
	f.must("request.answer", answer(r.GetId(), "allow", ""))
	// Silence counts from the answer, not from before the request.
	time.Sleep(d / 2)
	f.agent.release <- nil
	f.waitIdle(sid)
	if got := f.lastTurn(sid); got != "TURN_STATUS_COMPLETED" {
		t.Fatalf("last turn %s", got)
	}
}

func TestQuietTurnSaysSoUntilItEnds(t *testing.T) {
	const d = 300 * time.Millisecond
	f := newFixture(t)
	f.app.stall = d
	create(f)
	f.must("session.send", send("hello"))
	f.started("hello")
	deadline := time.Now().Add(d)
	for f.session(sid).GetQuietSinceMs() == 0 {
		if time.Now().After(deadline) {
			t.Fatal("never said it was quiet")
		}
		time.Sleep(5 * time.Millisecond)
	}
	s := f.session(sid)
	if s.GetStopAtMs()-s.GetQuietSinceMs() != d.Milliseconds() {
		t.Fatalf("quiet since %d, stopped at %d", s.GetQuietSinceMs(), s.GetStopAtMs())
	}
	f.agent.release <- nil
	f.waitIdle(sid)
	if s := f.session(sid); s.GetQuietSinceMs() != 0 || s.GetStopAtMs() != 0 || f.lastTurn(sid) != "TURN_STATUS_COMPLETED" {
		t.Fatalf("after the turn: %v", s)
	}
}

func TestQuietTurnThatComesBackIsNoLongerQuiet(t *testing.T) {
	const d = 1500 * time.Millisecond
	f := newFixture(t)
	f.app.stall = d
	create(f)
	f.must("session.send", send("wake up"))
	f.started("wake up")
	until := func(what string, ok func(*apppb.Session) bool) {
		t.Helper()
		deadline := time.Now().Add(d)
		for !ok(f.session(sid)) {
			if time.Now().After(deadline) {
				t.Fatal(what)
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	until("never quiet", func(s *apppb.Session) bool { return s.GetQuietSinceMs() != 0 })
	first := f.session(sid).GetQuietSinceMs()
	f.agent.release <- nil
	// A sign of life ends the quiet, or, silent again, starts another.
	until("still quiet since before a sign of life", func(s *apppb.Session) bool { return s.GetQuietSinceMs() != first })
	f.agent.release <- nil
	f.waitIdle(sid)
	if got := f.lastTurn(sid); got != "TURN_STATUS_COMPLETED" {
		t.Fatalf("last turn %s", got)
	}
}
