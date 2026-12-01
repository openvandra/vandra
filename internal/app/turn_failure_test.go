package app

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

func TestEarlierWorkFailureKeepsItsRecoveryCode(t *testing.T) {
	f, _ := recoveryFixture(t, ErrEarlierWork, 10000)
	f.must("session.send", send("new settings"))
	f.waitIdle(sid)
	if s := f.session(sid); s.GetLastTurn().GetCode() != "earlier_work" || f.turn(1).GetOutcome().GetCode() != "earlier_work" {
		t.Fatalf("missing recovery code: %v", s.GetLastTurn())
	}
}

func TestStoppingEarlierWorkClearsItsNoticeWithoutAProvider(t *testing.T) {
	calls := make(chan string, 4)
	f := newFixtureWith(t, func(g *gate) Agent { return heldStopGate{stopGate{gate: g, calls: calls, turning: new(atomic.Int32)}} }, func(a *App) { a.workWait = 10 * time.Millisecond; a.workPoll = time.Millisecond })
	create(f)
	f.must("session.send", send("first"))
	f.waitIdle(sid)
	if err := f.app.srv.Update(f.ctx, func(tx state.Tx) error {
		s, err := loadSession(tx, sid)
		if err != nil {
			return err
		}
		s.Provider = pid
		return saveSession(tx, s)
	}); err != nil {
		t.Fatal(err)
	}
	f.must("session.stop", &apppb.StopSession{SessionId: sid})
	f.called(calls, "stop:n1")
	f.eventually("earlier work stopped", func() bool { return f.session(sid).GetLastTurn() == nil })
	if f.turn(1).GetOutcome().GetCode() != "earlier_work" {
		t.Fatal("historical outcome changed")
	}
}

type heldStopGate struct{ stopGate }

func (g heldStopGate) Turn(_ context.Context, _ SessionRef, _ Prompt, out Output) error {
	if err := out.Bind("n1"); err != nil {
		return err
	}
	return ErrEarlierWork
}
