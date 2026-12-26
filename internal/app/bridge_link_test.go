package app

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/openvandra/vandra/internal/apppb"
)

type brokenExitEngine struct{ *caller }

func (e *brokenExitEngine) Serve(_ context.Context, _ BridgeCaller, _ *Provider, _ *apppb.BridgeTurn, send func(*apppb.BridgeEvent) error) error {
	if err := send(&apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Text{Text: "partial"}}); err != nil {
		return err
	}
	return errors.New("synthetic engine words /private/path")
}

// An answer that breaks after some of it reached the agent, which the
// agent sees only as "Server error mid-response", is logged at both ends:
// at the requester, where the exchange broke and after how many events;
// at the Exit, why its turn failed. The engine's words are in neither.
func TestABrokenExitAnswerIsLoggedAtBothEnds(t *testing.T) {
	var logged bytes.Buffer
	defer slog.SetDefault(slog.Default())
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, nil)))
	f := exitHost(t)
	kp, share, _ := f.redeem(t)
	f.app.gens.register(Offered{ID: "gate", Name: "Synthetic broken engine", Agent: &brokenExitEngine{f.app.agent("gate").(*caller)}}, "")
	cl := f.client(t, kp, share)
	var got []*apppb.BridgeEvent
	err := exchangeBridge(f.ctx, cl, nil, &apppb.EngineOpen{Agent: "gate"}, &apppb.BridgeTurn{},
		func(e *apppb.BridgeEvent) error { got = append(got, e); return nil }, func(err error) error { return err })
	if err == nil || len(got) != 1 {
		t.Fatalf("events %v, err %v", got, err)
	}
	log := logged.String()
	for _, want := range []string{
		`msg="bridge link failed" stage=read events=1`, "cause=remote_failure code=failed",
		`msg="exit turn failed" cause=engine_io`,
	} {
		if !strings.Contains(log, want) {
			t.Errorf("no %q in\n%s", want, log)
		}
	}
	if strings.Contains(log, "private") {
		t.Error("the log carries the engine's words")
	}
}
