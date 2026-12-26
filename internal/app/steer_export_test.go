package app

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/apppb"
)

type steeringPlugin interface {
	Batching
	Transcript(SessionRef) Transcript
	Steerer
	Turn(context.Context, SessionRef, Prompt, Output) error
	Close()
}

type pluginGate struct {
	*gate
	Batching
	plugin steeringPlugin
}

func (g pluginGate) Transcript(s SessionRef) Transcript { return g.plugin.Transcript(s) }

func (g pluginGate) Turn(ctx context.Context, s SessionRef, p Prompt, out Output) error {
	g.started <- p.Text
	return g.plugin.Turn(ctx, s, p, out)
}

func (g pluginGate) Steer(ctx context.Context, s SessionRef, p Prompt) error {
	return g.plugin.Steer(ctx, s, p)
}

// CheckSilentSteering exercises the Node with a plugin supplied by app_test.
func CheckSilentSteering(t *testing.T, p steeringPlugin, dir, mode string) {
	startsProcesses(t)
	f := newFixtureWith(t, func(g *gate) Agent { return pluginGate{g, p, p} })
	defer p.Close()
	wait := func(name string) {
		for deadline := time.Now().Add(3 * time.Second); ; {
			if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("plugin did not receive %s", name)
			}
			time.Sleep(time.Millisecond)
		}
	}
	create(f)
	f.must("session.send", send("original"))
	f.started("original")
	wait("turn")
	f.must("session.send", send("later"))
	f.must("session.send", &apppb.SendMessage{SessionId: sid, Text: "once", Steer: true, SentId: sentNext})
	wait("steer")
	budget := 4 * time.Second
	switch mode {
	case "missing index":
		f.app.transcripts.forget(sid)
		go func() { _, _ = f.app.transcripts.index(f.ctx, sid) }()
		wait("lookup")
		fallthrough
	case "user cancels first":
		f.must("turn.cancel", &apppb.CancelTurn{SessionId: sid})
	case "blocked transcript":
		budget += steerWait
		if err := os.WriteFile(filepath.Join(dir, "transcript"), []byte("{}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		// Hold the real transcript index lock across the terminal write.
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go func() { _, _ = f.app.transcripts.refresh(ctx, sid) }()
		wait("stream")
	}
	for deadline := time.Now().Add(budget); f.session(sid).GetState() != apppb.SessionState_SESSION_STATE_IDLE; {
		if time.Now().After(deadline) {
			t.Fatalf("silent plugin left the session in %v", f.session(sid).GetState())
		}
		time.Sleep(10 * time.Millisecond)
	}
	check := func() {
		s := f.session(sid)
		if s.GetTurns() != 1 || s.GetRetry() != nil || s.GetLastTurn().GetStatus() != apppb.TurnStatus_TURN_STATUS_FAILED || s.GetLastTurn().GetError() != ErrSteerUnconfirmed.Error() {
			t.Fatal("missing terminal steering failure")
		}
		record := f.turn(1)
		if record.End != nil || record.Usage != nil {
			t.Fatal("unavailable transcript reported as measured")
		}
		if !f.queueIndex(sid).GetPaused() || queueOf(f.queue(sid)) != "later" || record.GetUnconfirmedSteer() == 0 {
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
	done := make(chan error, 1)
	go func() {
		done <- p.Turn(ctx, SessionRef{ID: "other"}, Prompt{Text: "next"}, nilOutput{})
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("the other session did not finish")
	}
	check()
}

type nilOutput struct{ Output }

func (nilOutput) Submitted() {}
