package app

import (
	"errors"
	"math"
	"testing"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func TestExitCallerStatusTracksOnlyItsUsageAndVerifiedReachability(t *testing.T) {
	host := exitHost(t)
	caller, _, _, _ := newNodeFixtures(t, withBridges(t))
	p := addRouterExit(t, host, caller)
	status := func() *apppb.ExitStatus {
		b, err := (exitQuery{caller.app, "exit.status"}).Query(caller.ctx, keywire.Peer{Role: keywire.RoleMember}, nil)
		if err != nil {
			t.Fatal(err)
		}
		got := &apppb.ExitStatuses{}
		if err = proto.Unmarshal(b, got); err != nil {
			t.Fatal(err)
		}
		if len(got.Exits) != 1 {
			t.Fatalf("statuses: %v", got)
		}
		return got.Exits[0]
	}
	if got := status(); got.Reachability != "reachable" || got.Turns != 0 {
		t.Fatalf("new caller: %v", got)
	}
	turn := &apppb.BridgeTurn{Items: []*apppb.BridgeItem{{Kind: &apppb.BridgeItem_User{User: "hello"}}}}
	if err := caller.app.answerBridge(caller.ctx, p, "", turn, func(*apppb.BridgeEvent) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if got := status(); got.Turns != 1 || got.OutputTokens != 1 {
		t.Fatalf("usage: %v", got)
	}
	// A failed reachability probe preserves usage and names the evidence time.
	caller.app.finishExitDiscovery(p.ExitId, nil, 0, errors.New("synthetic offline host"))
	if got := status(); got.Reachability != "unreachable" || got.CheckedMs == 0 || got.Turns != 1 {
		t.Fatalf("offline: %v", got)
	}
	caller.app.recordExitUsage(p.ExitId, &apppb.BridgeUsage{Input: math.MaxInt64, Output: math.MaxInt64})
	caller.app.recordExitUsage(p.ExitId, &apppb.BridgeUsage{Input: 10, Output: -1})
	if got := status(); got.InputTokens != math.MaxInt64 || got.OutputTokens != math.MaxInt64 {
		t.Fatalf("wrapped usage: %v", got)
	}
}

func TestExitSessionChoiceDoesNotRequireHostInCallerRoster(t *testing.T) {
	host := exitHost(t)
	caller, _, _, _ := newNodeFixtures(t, withBridges(t))
	p := addRouterExit(t, host, caller)
	caller.must("session.model", &apppb.SetModel{SessionId: sidA, Provider: p.Id})
	turn := &turn{ref: SessionRef{Provider: &Provider{ID: p.Id}}}
	if err := caller.app.checkTurnChoice(caller.ctx, sidA, turn); err != nil {
		t.Fatalf("Exit host judged as an owner: %v", err)
	}
}
