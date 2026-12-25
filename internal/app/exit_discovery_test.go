package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	keywire "github.com/openvandra/keywire/go"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
)

func TestExitRoutingUsesDiscoverySnapshot(t *testing.T) {
	for _, mode := range []string{"verified", "unverified", "stale", "ended", "unreachable", "slow"} {
		t.Run(mode, func(t *testing.T) {
			f := exitHost(t)
			asking, _, _, _ := newNodeFixtures(t, withBridges(t))
			// Exercise routing alone: invalidation deliberately asks the
			// discovery loop to contact the host in the background.
			asking.stop()
			p := addRouterExit(t, f, asking)
			switch mode {
			case "unverified":
				asking.app.exitFailing(p.ExitId)
			case "stale":
				if err := asking.srv.Update(asking.ctx, func(tx state.Tx) error {
					rec, err := loadExitOffer(tx, p.ExitId)
					if err != nil {
						return err
					}
					rec.FetchedMs = time.Now().Add(-exitDiscoveryTTL).UnixMilli()
					return putMessage(tx, exitOffers, p.ExitId, rec)
				}); err != nil {
					t.Fatal(err)
				}
			}
			// A successfully discovered but now unreachable host cannot delay routing.
			// Any query made by routing would fail, excluding the verified candidate.
			var queries atomic.Int32
			release := make(chan struct{})
			slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				queries.Add(1)
				<-release
				w.WriteHeader(http.StatusServiceUnavailable)
			}))
			defer slow.Close()
			defer close(release)
			if mode == "unreachable" || mode == "slow" {
				endpoint := "http://127.0.0.1:1"
				if mode == "slow" {
					endpoint = slow.URL
				}
				if err := asking.srv.Update(asking.ctx, func(tx state.Tx) error {
					e, err := loadExit(tx, p.ExitId)
					if err != nil {
						return err
					}
					e.Host.Endpoints = []string{endpoint}
					e.Host.Relays = nil
					return putMessage(tx, exits, e.Id, e)
				}); err != nil {
					t.Fatal(err)
				}
			}
			for len(f.connections) > 0 {
				<-f.connections
			}
			if mode == "ended" {
				asking.app.invalidateExitDiscovery(p.ExitId)
			}
			start := time.Now()
			_, choices := asking.app.routerCandidates(asking.ctx, p, "synthetic-model", nil)
			seen := choices[candidateOf(p, "synthetic-model").ID] != nil
			if time.Since(start) > 250*time.Millisecond {
				t.Fatal("routing waited for host discovery")
			}
			want := mode == "verified" || mode == "unreachable" || mode == "slow"
			if queries.Load() != 0 || len(f.connections) != 0 {
				t.Fatal("routing contacted an Exit host")
			}
			if seen != want {
				t.Fatalf("executable=%v want %v", seen, want)
			}
		})
	}
}

func TestExitDiscoveryFailureInvalidatesSnapshot(t *testing.T) {
	f := exitHost(t)
	asking, _, _, _ := newNodeFixtures(t, withBridges(t))
	p := addRouterExit(t, f, asking)
	if asking.app.cachedExitEngines(asking.ctx, p.ExitId) == nil {
		t.Fatal("initial discovery missing")
	}
	if err := asking.srv.Update(asking.ctx, func(tx state.Tx) error {
		e, err := loadExit(tx, p.ExitId)
		if err != nil {
			return err
		}
		e.Host.Endpoints = []string{"http://127.0.0.1:1"}
		e.Host.Relays = nil
		return putMessage(tx, exits, e.Id, e)
	}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(asking.ctx, 100*time.Millisecond)
	defer cancel()
	if err := asking.app.refreshExitEngines(ctx, p.ExitId); err == nil {
		t.Fatal("unreachable host verified")
	}
	if asking.app.cachedExitEngines(asking.ctx, p.ExitId) != nil {
		t.Fatal("failed discovery retained executable snapshot")
	}
}

func TestExitDispatchRefusalUsesRouterFallback(t *testing.T) {
	f := exitHost(t)
	asking, _, nodes, _ := newNodeFixtures(t, withBridges(t))
	p := addRouterExit(t, f, asking)
	asking.send(sidA, "hold")
	var running *turn
	asking.eventually("active turn", func() bool {
		asking.app.mu.Lock()
		defer asking.app.mu.Unlock()
		running = asking.app.active[sidA]
		return running != nil
	})
	local := &apppb.Provider{Kind: apppb.ProviderKind_PROVIDER_KIND_BRIDGE, Node: nodes.self.String(), Engine: "gate"}
	running.routeMu.Lock()
	running.routed = true
	running.upstream = &routedUpstream{provider: p, model: "synthetic-model", fallbacks: []*routedUpstream{{provider: local, model: "synthetic-model"}}}
	running.routeMu.Unlock()
	token, err := keywire.VerifyToken(f.offer.Invite, f.pair.network, time.Now(), Domain)
	if err != nil {
		t.Fatal(err)
	}
	f.change(t, keywire.Peer{Guest: &keywire.GuestPeer{Share: token.Share}}, func(g *apppb.ExitGrant) { g.Revoked = true })
	var text string
	err = asking.app.answerBridge(asking.ctx, p, sidA, &apppb.BridgeTurn{Model: "synthetic-model", Items: []*apppb.BridgeItem{{Kind: &apppb.BridgeItem_User{User: "fallback answer"}}}}, func(e *apppb.BridgeEvent) error {
		text += e.GetText()
		if e.GetError() != nil {
			t.Errorf("fallback failed: %v", e.GetError())
		}
		return nil
	})
	if err != nil || !strings.Contains(text, "fallback answer") {
		t.Fatalf("fallback: %v %q", err, text)
	}
	if asking.app.cachedExitEngines(asking.ctx, p.ExitId) != nil {
		t.Fatal("refused grant still executable")
	}
	if running.routeVia.Load().GetExitId() != "" {
		t.Fatal("fallback retained Exit route")
	}
	asking.app.agent("gate").(*caller).hold <- struct{}{}
	asking.waitIdle(sidA)
}
