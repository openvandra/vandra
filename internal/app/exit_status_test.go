package app

import (
	"errors"
	"math"
	"testing"
	"time"

	"github.com/openvandra/keywire/go/state"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/vandra/internal/apppb"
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
	if got := status(); got.Reachability != "reachable" || got.Turns != 0 || got.PlaintextFallback {
		t.Fatalf("new caller: %v", got)
	}
	// An Exit listing an agent without its protected storage is shown so.
	fallback := proto.CloneOf(caller.app.cachedExitEngines(caller.ctx, p.ExitId))
	if len(fallback.GetEngines()) == 0 {
		t.Fatal("no listing")
	}
	fallback.Engines[0].PlaintextFallback = true
	if err := caller.app.keepExitOffer(caller.ctx, p.ExitId, fallback, time.Now()); err != nil {
		t.Fatal(err)
	}
	if got := status(); got.Reachability != "reachable" || !got.PlaintextFallback {
		t.Fatalf("fallback not shown: %v", got)
	}
	turn := &apppb.BridgeTurn{Items: []*apppb.BridgeItem{{Kind: &apppb.BridgeItem_User{User: "hello"}}}}
	if err := caller.app.answerBridge(caller.ctx, p, "", turn, func(*apppb.BridgeEvent) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if got := status(); got.Turns != 1 || got.OutputTokens != 1 {
		t.Fatalf("usage: %v", got)
	}
	// A failed reachability probe preserves usage and names the evidence time.
	caller.app.exitFailing(p.ExitId)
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
	caller.must("session.update", &apppb.UpdateSession{SessionId: sidA, Provider: proto.String(p.Id), Model: proto.String(""), Effort: proto.String("")})
	turn := &turn{ref: SessionRef{Provider: &Provider{ID: p.Id}}}
	if err := caller.app.checkTurnChoice(caller.ctx, sidA, turn); err != nil {
		t.Fatalf("Exit host judged as an owner: %v", err)
	}
}

func TestExitCallerRecordsTerminalGrantEvidence(t *testing.T) {
	for _, want := range []string{"revoked", "expired"} {
		t.Run(want, func(t *testing.T) {
			host := exitHost(t)
			caller, _, _, _ := newNodeFixtures(t, withBridges(t))
			p := addRouterExit(t, host, caller)
			var e *apppb.Exit
			if err := caller.srv.Update(caller.ctx, func(tx state.Tx) error { var err error; e, err = loadExit(tx, p.ExitId); return err }); err != nil {
				t.Fatal(err)
			}
			token, err := keywire.VerifyToken(e.Share, host.pair.network, time.Now(), Domain)
			if err != nil {
				t.Fatal(err)
			}
			if want == "revoked" {
				host.change(t, keywire.Peer{Guest: &keywire.GuestPeer{Share: token.Share}}, func(g *apppb.ExitGrant) { g.Revoked = true })
				_ = caller.app.refreshExitEngines(caller.ctx, e.Id)
			} else {
				e.ChangedMs = time.Now().UnixMilli()
				e.Share, err = host.net.SignShare(token.Share, token.Grantee, token.Grant, time.Now().Add(20*time.Millisecond))
				if err != nil {
					t.Fatal(err)
				}
				time.Sleep(30 * time.Millisecond)
				caller.app.recordExitGrantState(caller.ctx, e, errors.New("offline"))
			}
			// A later failed probe and usage update cannot erase terminal evidence.
			caller.app.recordExitGrantState(caller.ctx, e, errors.New("offline"))
			caller.app.recordExitUsage(e.Id, &apppb.BridgeUsage{Output: 1})
			caller.app.exitFailing(e.Id)
			b, err := caller.app.exitStatuses(caller.ctx)
			if err != nil {
				t.Fatal(err)
			}
			got := &apppb.ExitStatuses{}
			if err := proto.Unmarshal(b, got); err != nil {
				t.Fatal(err)
			}
			if len(got.Exits) != 1 || got.Exits[0].Reachability != want || got.Exits[0].Turns != 1 {
				t.Fatalf("status: %v", got)
			}
		})
	}
}
