package app

import (
	"errors"
	"os"
	"testing"
	"time"

	keywire "github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
	"github.com/Bowl42/vandra/internal/router"
	"google.golang.org/protobuf/proto"
)

func init() {
	if len(os.Args) == 2 && os.Args[1] == "router-sticky-fixture" {
		if router.ServeSticky(os.Stdin, os.Stdout) != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
}
func TestRouterKeepsTheAnsweringUpstreamThroughContinuations(t *testing.T) {
	p, err := router.Start(t.Context(), "sticky", []string{os.Args[0], "router-sticky-fixture"})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	one, two, _, twoNodes := newNodeFixtures(t, withBridges(t), func(a *App) { a.Routers = map[string]*router.Plugin{"sticky": p} })
	// A shared default is a Network setting, rather than a picker mutation.
	one.must("router.save", &apppb.SaveRouter{Router: "sticky"})
	two.app.pullAllRouters(two.ctx)
	if err := two.srv.Update(two.ctx, func(tx state.Tx) error {
		d, err := loadRouterSettings(tx)
		if err == nil && d.GetRouter() != "sticky" {
			t.Fatalf("Network default not shared: %+v", d)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	one.reject("invalid", "session.update", &apppb.UpdateSession{SessionId: sidA, Router: proto.String("missing")})
	one.must("session.update", &apppb.UpdateSession{SessionId: sidA, Router: proto.String("manual")})
	if one.session(sidA).GetRouter() != "manual" {
		t.Fatal("override not stored")
	}
	one.must("session.update", &apppb.UpdateSession{SessionId: sidA, Router: proto.String("")})
	id, _ := bridgeTo(t, one, twoNodes.self, "gate", "")
	picked := one.storedProvider(id)
	one.send(sidA, "hold")
	deadline := time.Now().Add(3 * time.Second)
	var running *turn
	for running == nil {
		one.app.mu.Lock()
		running = one.app.active[sidA]
		one.app.mu.Unlock()
		if time.Now().After(deadline) {
			t.Fatal("turn did not start")
		}
		time.Sleep(time.Millisecond)
	}
	running.routeMu.Lock()
	_, busy := one.app.routeBridge(one.ctx, picked, sidA, &apppb.BridgeTurn{})
	running.routeMu.Unlock()
	if !errors.Is(busy, errRouterBusy) {
		t.Fatalf("concurrent routing was queued: %v", busy)
	}
	in := &apppb.BridgeTurn{Model: "synthetic-model"}
	selected, err := one.app.routeBridge(one.ctx, picked, sidA, in)
	if err != nil || selected == nil || selected.provider.GetNode() != picked.GetNode() {
		t.Fatalf("first selection %+v: %v", selected, err)
	}
	// Changing the user's pick during this turn cannot move a tool continuation.
	other := &apppb.Provider{Node: picked.GetNode(), Engine: "different"}
	again, err := one.app.routeBridge(one.ctx, other, sidA, &apppb.BridgeTurn{Model: "changed"})
	if err != nil || again != selected {
		t.Fatalf("continuation moved: %+v (%v)", again, err)
	}
	one.app.agent("gate").(*caller).hold <- struct{}{}
	one.waitIdle(sidA)
	via := one.turnAt(sidA, turnID(one.session(sidA).GetTurns())).GetVia()
	if via.GetNode() != picked.GetNode() || via.GetAgent() != "gate" || via.GetModel() != "synthetic-model" {
		t.Fatalf("answer not recorded: %+v", via)
	}
}

func TestRouterCandidatesDistinguishAnUnavailableEngineFromItsNode(t *testing.T) {
	one, _, oneNodes, twoNodes := newNodeFixtures(t, withBridges(t))
	id, _ := bridgeTo(t, one, twoNodes.self, "missing", "")
	pick := one.storedProvider(id)
	previous := &apppb.TurnVia{Node: twoNodes.self.String(), Agent: "gate", Model: "custom-model"}
	candidates, _ := one.app.routerCandidates(one.ctx, pick, "picked-model", previous)
	sawPick, sawPrevious := false, false
	for _, c := range candidates {
		if c.ID == candidateOf(pick, "picked-model").ID {
			sawPick = true
			if c.Reachable == nil || *c.Reachable {
				t.Fatal("missing engine reported reachable because its Node answered")
			}
		}
		if c.ID == viaCandidate(previous) {
			sawPrevious = true
			if c.Reachable == nil || !*c.Reachable {
				t.Fatal("available previous engine lost its custom model")
			}
		}
	}
	if sawPick || !sawPrevious {
		t.Fatal("known upstreams missing from candidates")
	}
	if err := one.srv.Update(one.ctx, func(tx state.Tx) error {
		return putMessage(tx, limits, "home:gate", &apppb.ProviderLimits{Provider: "home:gate", Windows: []*apppb.LimitWindow{{Id: "five_hour", Label: "5 hours", Kind: apppb.LimitKind_LIMIT_KIND_FIVE_HOUR}}})
	}); err != nil {
		t.Fatal(err)
	}
	previous = &apppb.TurnVia{Node: oneNodes.self.String(), Agent: "gate"}
	candidates, _ = one.app.routerCandidates(one.ctx, pick, "picked-model", previous)
	for _, c := range candidates {
		if c.ID == viaCandidate(previous) && len(c.Limits) == 0 {
			t.Fatal("keeping the previous candidate dropped its observed limits")
		}
	}

}

func TestRouterCannotExecuteADisabledStoredSignIn(t *testing.T) {
	one, _, nodes, _ := newNodeFixtures(t, withBridges(t))
	id, _ := bridgeTo(t, one, nodes.self, "gate", "")
	pick := one.storedProvider(id)
	one.must("agent.setOwn", &apppb.SetAgentOwn{Agent: "gate", Off: proto.Bool(true)})
	previous := &apppb.TurnVia{Node: nodes.self.String(), Agent: "gate"}
	candidates, choices := one.app.routerCandidates(one.ctx, pick, "", previous)
	for _, c := range candidates {
		if c.ID == viaCandidate(previous) {
			t.Fatal("disabled sign-in offered to router")
		}
	}
	if choices[viaCandidate(previous)] != nil {
		t.Fatal("disabled stored sign-in executable")
	}
	if _, _, err := one.app.engine(one.ctx, "gate", ""); err == nil {
		t.Fatal("stale or manual choice bypassed own configuration")
	}
	one.must("agent.setOwn", &apppb.SetAgentOwn{Agent: "gate", Off: proto.Bool(false)})
	if _, _, err := one.app.engine(one.ctx, "gate", ""); err != nil {
		t.Fatal(err)
	}
}

func TestNetworkRouterRequiresPermanentDevice(t *testing.T) {
	f, _ := newMessagingFixture(t)
	f.stop()
	d := newFakeDevices()
	f.app.Devices = d
	permanent := peerOf(1, keywire.RoleMember)
	temporary := peerOf(2, keywire.RoleMember)
	d.standings[permanent.Key.String()] = "member"
	d.standings[temporary.Key.String()] = "temporary"
	if err := f.doAs(permanent, "router.save", &apppb.SaveRouter{Router: "manual"}); err != nil {
		t.Fatal(err)
	}
	for _, peer := range []keywire.Peer{temporary, peerOf(3, keywire.RoleGuest), peerOf(4, keywire.RoleMember)} {
		if err := f.doAs(peer, "router.save", &apppb.SaveRouter{}); rejected(err) != "forbidden" {
			t.Fatalf("Network router accepted unauthorized device: %v", err)
		}
	}
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		held, err := loadRouterSettings(tx)
		if err == nil && held.GetRouter() != "manual" {
			t.Fatal("rejected mutation changed Network router")
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.doAs(temporary, "session.update", &apppb.UpdateSession{SessionId: sidA, Router: proto.String("manual")}); err != nil {
		t.Fatalf("temporary device cannot choose its session router: %v", err)
	}
}

func TestStickyUsesHealthyPreviousWhenPickIsNotAdvertised(t *testing.T) {
	p, err := router.Start(t.Context(), "sticky", []string{os.Args[0], "router-sticky-fixture"})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	one, two, _, nodes := newNodeFixtures(t, withBridges(t))
	id, _ := bridgeTo(t, one, nodes.self, "missing", "")
	pick := one.storedProvider(id)
	previous := &apppb.TurnVia{Node: nodes.self.String(), Agent: "gate"}
	candidates, choices := one.app.routerCandidates(one.ctx, pick, "", previous)
	request := router.RouteRequest{Candidates: candidates, Pick: candidateOf(pick, "").ID, Previous: viaCandidate(previous)}
	if choices[request.Pick] != nil {
		t.Fatal("unadvertised pick is executable")
	}
	decision := p.Route(one.ctx, request)
	selected := choices[decision.Candidate]
	if selected == nil || decision.Candidate != request.Previous {
		t.Fatalf("Sticky did not select healthy previous upstream: %+v", decision)
	}
	if _, _, err := two.app.engine(two.ctx, selected.provider.GetEngine(), selected.provider.GetEngineProvider()); err != nil {
		t.Fatalf("selected upstream cannot dispatch: %v", err)
	}
}
