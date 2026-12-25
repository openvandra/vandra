package app

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/apppb"
	"github.com/openvandra/vandra/internal/router"
	"google.golang.org/protobuf/proto"
)

// failingRouter decides nothing.
type failingRouter struct{}

func (failingRouter) Info() router.RouterInfo { return router.RouterInfo{ID: "broken", Name: "broken"} }
func (failingRouter) Decide(context.Context, router.RouteRequest) (router.RouteDecision, error) {
	return router.RouteDecision{}, errors.Join(router.ErrStart, errors.New("synthetic/private/path"))
}
func (failingRouter) Close() {}

func TestRouterFallbackIsRecordedOnTheTurn(t *testing.T) {
	one, _, _, twoNodes := newNodeFixtures(t, withBridges(t), func(a *App) {
		a.Routers = map[string]router.Router{"broken": failingRouter{}}
	})
	one.must("session.update", &apppb.UpdateSession{SessionId: sidA, Router: proto.String("broken")})
	id, _ := bridgeTo(t, one, twoNodes.self, "gate", "")
	picked := one.storedProvider(id)
	one.send(sidA, "hold")
	deadline := time.Now().Add(3 * time.Second)
	for {
		one.app.mu.Lock()
		running := one.app.active[sidA]
		one.app.mu.Unlock()
		if running != nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("turn did not start")
		}
		time.Sleep(time.Millisecond)
	}
	selected, err := one.app.routeBridge(one.ctx, picked, sidA, &apppb.BridgeTurn{Model: "synthetic-model"})
	if err != nil || selected == nil || selected.provider.GetNode() != picked.GetNode() {
		t.Fatalf("a failed router did not leave the pick: %+v %v", selected, err)
	}
	one.app.agent("gate").(*caller).hold <- struct{}{}
	one.waitIdle(sidA)
	via := one.turnAt(sidA, turnID(one.session(sidA).GetTurns())).GetVia()
	if via.GetRouter() != "broken" || via.GetFallback() != router.ErrStart.Error() {
		t.Fatalf("fallback not recorded: %+v", via)
	}
}
