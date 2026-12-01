package app

import (
	"fmt"
	"testing"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

func TestEarlierWorkFailureKeepsItsRecoveryCode(t *testing.T) {
	f := newFixture(t)
	create(f)
	f.must("session.send", send("new settings"))
	f.started("new settings")
	f.agent.release <- fmt.Errorf("agent refused: %w", ErrEarlierWork)
	f.waitIdle(sid)
	if s := f.session(sid); s.GetLastTurn().GetCode() != "earlier_work" || f.turn(1).GetOutcome().GetCode() != "earlier_work" {
		t.Fatalf("missing recovery code: %v", s.GetLastTurn())
	}
}

func TestStoppingEarlierWorkClearsItsNoticeWithoutAProvider(t *testing.T) {
	f, calls := stopFixture(t)
	create(f)
	f.must("session.send", send("first"))
	f.started("first")
	f.agent.release <- ErrEarlierWork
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
