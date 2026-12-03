package app

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
	"github.com/Bowl42/vandra/internal/router"
	"google.golang.org/protobuf/proto"
)

func addRouterExit(t *testing.T, f *exitFixture, asking *fixture) *apppb.Provider {
	t.Helper()
	if err := asking.app.addExit(asking.ctx, &apppb.AddExit{Offer: f.offer, InvitePrivate: f.private}); err != nil {
		t.Fatal(err)
	}
	var found *apppb.Provider
	if err := asking.app.eachEntity(asking.ctx, providers, func(b []byte) {
		p := &apppb.Provider{}
		if proto.Unmarshal(b, p) == nil && p.ExitId != "" {
			found = p
		}
	}); err != nil {
		t.Fatal(err)
	}
	if found == nil {
		t.Fatal("missing Exit provider")
	}
	return found
}

func TestExitRouterCandidatesRequireLiveGrant(t *testing.T) {
	for _, mode := range []string{"active", "revoked", "expired", "removed", "entry removed", "unknown catalog"} {
		t.Run(mode, func(t *testing.T) {
			f := exitHost(t)
			if mode == "unknown catalog" {
				f.app.mu.Lock()
				f.app.models["gate"] = nil
				f.app.mu.Unlock()
			}
			asking, _, _, _ := newNodeFixtures(t, withBridges(t))
			p := addRouterExit(t, f, asking)
			var e *apppb.Exit
			if err := asking.srv.Update(asking.ctx, func(tx state.Tx) error { var err error; e, err = loadExit(tx, p.ExitId); return err }); err != nil {
				t.Fatal(err)
			}
			token, err := keywire.VerifyToken(e.Share, f.pair.network, time.Now(), Domain)
			if err != nil {
				t.Fatal(err)
			}
			peer := keywire.Peer{Guest: &keywire.GuestPeer{Share: token.Share}}
			switch mode {
			case "revoked":
				f.change(t, peer, func(g *apppb.ExitGrant) { g.Revoked = true })
			case "expired":
				f.change(t, peer, func(g *apppb.ExitGrant) { g.ExpiresMs = time.Now().UnixMilli() })
			case "entry removed":
				f.change(t, peer, func(g *apppb.ExitGrant) { g.Entries = nil })
			case "removed":
				if err := asking.srv.Update(asking.ctx, func(tx state.Tx) error { e.Removed = true; return putMessage(tx, exits, e.Id, e) }); err != nil {
					t.Fatal(err)
				}
			}
			_, _ = asking.app.refreshExitEngines(asking.ctx, p.ExitId)
			previous := &apppb.TurnVia{Node: p.Node, Agent: p.Engine, Provider: p.EngineProvider, Model: "synthetic-model", ExitId: p.ExitId}
			candidates, choices := asking.app.routerCandidates(asking.ctx, p, "synthetic-model", previous)
			want := mode == "active" || mode == "unknown catalog"
			id := candidateOf(p, "synthetic-model").ID
			seen := false
			for _, c := range candidates {
				if c.ID == id {
					seen = true
					if c.Reachable == nil || !*c.Reachable {
						t.Fatal("live Exit unreachable")
					}
				}
			}
			if seen != want || (choices[id] != nil) != want {
				t.Fatalf("Exit candidate=%v executable=%v want %v", seen, choices[id] != nil, want)
			}
			if want {
				u := choices[id]
				if u.provider.ExitId != p.ExitId {
					t.Fatal("grant lost in selection")
				}
				text := ""
				err := asking.app.answerBridge(asking.ctx, u.provider, "", &apppb.BridgeTurn{Model: u.model, Items: []*apppb.BridgeItem{{Kind: &apppb.BridgeItem_User{User: "routed Exit"}}}}, func(e *apppb.BridgeEvent) error { text += e.GetText(); return nil })
				if err != nil || !strings.Contains(text, "routed Exit") {
					t.Fatalf("Exit candidate could not execute: %v %s", err, text)
				}
			}
		})
	}
}

func TestExitRouterGrantIdentitySurvivesResume(t *testing.T) {
	plugin, err := router.Start(t.Context(), "sticky", []string{os.Args[0], "router-sticky-fixture"})
	if err != nil {
		t.Fatal(err)
	}
	defer plugin.Close()
	f := exitHost(t)
	asking, _, _, _ := newNodeFixtures(t, withBridges(t), func(a *App) { a.Routers = map[string]*router.Plugin{"sticky": plugin} })
	p := addRouterExit(t, f, asking)
	asking.must("router.save", &apppb.SaveRouter{Router: "sticky"})
	asking.send(sidA, "hold")
	var running *turn
	asking.eventually("active router turn", func() bool {
		asking.app.mu.Lock()
		defer asking.app.mu.Unlock()
		running = asking.app.active[sidA]
		return running != nil
	})
	selected, err := asking.app.routeBridge(asking.ctx, p, sidA, &apppb.BridgeTurn{Model: "synthetic-model"})
	if err != nil || selected == nil || selected.provider.ExitId != p.ExitId {
		t.Fatalf("Exit routing: %v %v", selected, err)
	}
	via := running.routeVia.Load()
	if via.ExitId != p.ExitId || viaCandidate(via) != candidateOf(p, "synthetic-model").ID {
		t.Fatal("recorded route lost grant")
	}
	other := proto.CloneOf(p)
	other.ExitId = "another-grant"
	if candidateOf(other, "synthetic-model").ID == viaCandidate(via) {
		t.Fatal("candidate identity crossed grants")
	}
	running.routeMu.Lock()
	running.routed = false
	running.reattach = true
	running.record.Via = proto.CloneOf(via)
	running.routeMu.Unlock()
	resumed, err := asking.app.routeBridge(context.Background(), p, sidA, &apppb.BridgeTurn{})
	if err != nil || resumed.provider.ExitId != p.ExitId {
		t.Fatalf("resume lost grant: %v %v", resumed, err)
	}
	token, err := keywire.VerifyToken(f.offer.Invite, f.pair.network, time.Now(), Domain)
	if err != nil {
		t.Fatal(err)
	}
	f.change(t, keywire.Peer{Guest: &keywire.GuestPeer{Share: token.Share}}, func(g *apppb.ExitGrant) { g.Revoked = true })
	_, _ = asking.app.refreshExitEngines(asking.ctx, p.ExitId)
	running.routeMu.Lock()
	running.routed = false
	running.reattach = false
	running.routeMu.Unlock()
	_, err = asking.app.routeBridge(asking.ctx, p, sidA, &apppb.BridgeTurn{Model: "synthetic-model"})
	mustDenyExitOperation(t, err)
	asking.app.agent("gate").(*caller).hold <- struct{}{}
	asking.waitIdle(sidA)
}
