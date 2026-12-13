package app

import (
	"errors"
	"testing"

	"github.com/Bowl42/vandra/internal/apppb"
)

func TestDirectCompactionsKeepCancellationPauseUntilMessageRuns(t *testing.T) {
	f, g := newCompactFixture(t)
	f.must("session.send", send("first"))
	f.started("first")
	f.must("session.send", send("waiting"))
	f.must("session.send", send("second"))
	f.must("turn.cancel", &apppb.CancelTurn{SessionId: sid})
	f.waitIdle(sid)
	// Neither a transient failure nor a later success can replace the pause
	// with the outcome of the most recent compaction.
	for _, result := range []error{errors.New("503 service unavailable"), nil} {
		f.must("session.compact", compactNow())
		f.started("compact")
		if r := f.turnRecord(sid); r.StartReason != apppb.StartReason_START_REASON_DIRECT || !r.KeepQueuePaused {
			t.Fatalf("direct compaction %v", r)
		}
		g.release <- result
		f.waitIdle(sid)
		if got := queueKinds(f.queue(sid)); got != "waiting,second" || f.session(sid).Retry != nil {
			t.Fatalf("queue %q after %v", got, result)
		}
	}
	f.must("queue.remove", &apppb.Unqueue{SessionId: sid, Id: f.queue(sid)[0].Id, Run: true})
	f.started("waiting")
	g.release <- nil
	f.started("second")
	g.release <- nil
	f.waitIdle(sid)
	f.must("session.compact", compactNow())
	f.started("compact")
	f.must("session.send", send("new"))
	g.release <- nil
	f.started("new")
	g.release <- nil
	f.waitIdle(sid)
}

func TestRunningCompactionKeepsCancellationPauseAcrossRestart(t *testing.T) {
	f := newFixtureWith(t, func(g *gate) Agent { return resumableCompact{g} })
	create(f)
	setCompactSession(f, func(s *apppb.Session) { s.Native = "native" })
	f.must("session.send", send("first"))
	f.started("first")
	f.must("session.send", send("waiting"))
	f.must("session.compact", compactNow())
	f.must("turn.cancel", &apppb.CancelTurn{SessionId: sid})
	f.waitIdle(sid)
	f.stop()
	f.must("queue.remove", &apppb.Unqueue{SessionId: sid, Id: f.queue(sid)[1].Id, Run: true})
	f.restart()
	f.started("compact")
	f.stopWith(ErrDetached)
	f.restart()
	f.started("summary-turn")
	f.agent.release <- nil
	f.waitIdle(sid)
	if got := queueKinds(f.queue(sid)); got != "waiting" || f.lastTurn(sid) != "TURN_STATUS_COMPLETED" || f.session(sid).Turns != 2 {
		t.Fatalf("queue %q after restart: %v", got, f.session(sid))
	}
}
