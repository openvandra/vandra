package app

import (
	"context"
	"runtime"
	"strings"
	"testing"

	"github.com/openvandra/vandra/internal/apppb"
)

func TestExitKeepsTheToolHostsPlatform(t *testing.T) {
	host := exitHost(t)
	engine := &checkpointExitEngine{caller: host.app.agent("gate").(*caller), seen: make(chan *apppb.BridgeTurn, 4)}
	engine.live.Store(true)
	host.app.gens.register(Offered{ID: "gate", Name: "Synthetic engine", Agent: engine}, "")
	asking, _, _, _ := newNodeFixtures(t, withBridges(t))
	provider := addRouterExit(t, host, asking)
	turn := exitTurn("inspect the workspace")
	turn.System = "Keep the instructions."
	turn.Tools = []*apppb.BridgeTool{{Name: "shell", Schema: "{}"}}
	strict := context.WithValue(asking.ctx, exitPolicyKey{}, exitPolicy{strict: true})
	for _, tc := range []struct {
		ctx     context.Context
		session string
	}{
		{asking.ctx, sidA}, {asking.ctx, sidA}, {asking.ctx, ""}, {strict, sidA},
	} {
		if err := asking.app.answerBridge(tc.ctx, provider, tc.session, turn, func(e *apppb.BridgeEvent) error {
			if e.GetError() != nil {
				t.Fatalf("answer: %v", e.GetError())
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	first, again, outside := <-engine.seen, <-engine.seen, <-engine.seen
	if private := <-engine.seen; private.System != turn.System {
		t.Fatal("strict privacy sent a platform note to the Exit")
	}
	if !strings.HasPrefix(first.System, turn.System+"\n\n") || !strings.Contains(strings.ToLower(first.System), runtime.GOOS) {
		t.Fatalf("missing local tool environment: %q", first.System)
	}
	if first.System != again.System || outside.System != turn.System || turn.System != "Keep the instructions." {
		t.Fatal("platform note accumulated or changed an external request")
	}
}

func TestMacToolEnvironmentNamesBSDCommands(t *testing.T) {
	got := exitToolPlatform("", "darwin")
	if !strings.Contains(got, "macOS") || !strings.Contains(got, "BSD") {
		t.Fatalf("Mac platform ambiguous: %q", got)
	}
}
