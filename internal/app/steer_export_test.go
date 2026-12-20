package app

import (
	"context"
	"testing"
	"time"

	"github.com/Bowl42/vandra/internal/apppb"
)

type steeringPlugin interface {
	Steerer
	Turn(context.Context, SessionRef, Prompt, Output) error
	Close()
}

type pluginGate struct {
	*gate
	plugin steeringPlugin
}

func (g pluginGate) Turn(ctx context.Context, s SessionRef, p Prompt, out Output) error {
	g.started <- p.Text
	return g.plugin.Turn(ctx, s, p, out)
}

func (g pluginGate) Steer(ctx context.Context, s SessionRef, p Prompt) error {
	return g.plugin.Steer(ctx, s, p)
}

// CheckSilentSteering exercises the Node with a plugin supplied by app_test.
func CheckSilentSteering(t *testing.T, p steeringPlugin) {
	startsProcesses(t)
	f := newFixtureWith(t, func(g *gate) Agent { return pluginGate{g, p} })
	defer p.Close()
	create(f)
	f.must("session.send", send("original"))
	f.started("original")
	f.must("session.send", send("later"))
	f.must("session.send", &apppb.SendMessage{SessionId: sid, Text: "once", Steer: true, SentId: sentNext})
	for deadline := time.Now().Add(steerWait + 5*time.Second); f.session(sid).GetState() != apppb.SessionState_SESSION_STATE_IDLE; {
		if time.Now().After(deadline) {
			t.Fatal("silent plugin left the turn running")
		}
		time.Sleep(10 * time.Millisecond)
	}
	check := func() {
		s := f.session(sid)
		if s.GetTurns() != 1 || s.GetRetry() != nil || s.GetLastTurn().GetStatus() != apppb.TurnStatus_TURN_STATUS_FAILED || s.GetLastTurn().GetError() != ErrSteerUnconfirmed.Error() {
			t.Fatal("missing terminal steering failure")
		}
		if !f.queueIndex(sid).GetPaused() || queueOf(f.queue(sid)) != "later" || f.turn(1).GetUnconfirmedSteer() == 0 {
			t.Fatal("unconfirmed steering did not pause the queue")
		}
		if sent := f.sentMessages(); len(sent) != 1 || sent[0].State != apppb.SentMessage_STATE_UNCONFIRMED || sent[0].Turn != turnID(1) {
			t.Fatal("unexpected steering confirmation")
		}
	}
	check()
	// The plugin answers this turn only after sending both late replies.
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if err := p.Turn(ctx, SessionRef{ID: "other"}, Prompt{Text: "next"}, nilOutput{}); err != nil {
		t.Fatal(err)
	}
	check()
}

type nilOutput struct{ Output }

func (nilOutput) Submitted() {}
