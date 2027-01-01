package app

import (
	"context"
	"errors"
	"reflect"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"github.com/openvandra/vandra/internal/router"
	"google.golang.org/protobuf/proto"
)

type slowCandidateNodes struct {
	Nodes
	armed   atomic.Bool
	delayed atomic.Bool
}

func (n *slowCandidateNodes) Others() []NodeInfo {
	// Others has no context. Only the candidate walk may consume the
	// delay, even if peer authorization or background sync lists Nodes first.
	if n.armed.Load() {
		pc, _, _, ok := runtime.Caller(1)
		walk := reflect.ValueOf((*App).routerCandidates).Pointer()
		if ok && runtime.FuncForPC(pc).Entry() == walk && n.armed.Swap(false) {
			time.Sleep(20 * time.Millisecond)
			n.delayed.Store(true)
		}
	}
	return n.Nodes.Others()
}

func TestRouterKeepsTheAnsweringUpstreamThroughContinuations(t *testing.T) {
	one, two, _, twoNodes := newNodeFixtures(t, withBridges(t), func(a *App) {
		a.Nodes = &slowCandidateNodes{Nodes: a.Nodes}
	})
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
	nodes := one.app.Nodes.(*slowCandidateNodes)
	nodes.armed.Store(true)
	selected, err := one.app.routeBridge(one.ctx, picked, sidA, in)
	if !nodes.delayed.Load() {
		t.Fatalf("candidate discovery delay did not run: %v", err)
	}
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
	info := &apppb.RouterInfo{}
	if err := proto.Unmarshal(one.rows(routersName)["sticky"], info); err != nil || !info.GetNetworkInstance() {
		t.Fatalf("turn lost the router's Network scope: %v (%v)", info, err)
	}
	stats := loadedPlugins(t, one).stats.get("sticky").proto("sticky")
	if via.GetDecidedUs() < 20000 || stats.P50Us != via.GetDecidedUs() {
		t.Errorf("candidate delay missing: %v %v", via, stats)
	}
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
	loadedPlugins(t, f)
	f.stop()
	d := newFakeDevices()
	f.app.Devices = d
	permanent := peerOf(1, keywire.RoleMember)
	temporary := peerOf(2, keywire.RoleMember)
	d.stand(permanent.Key.String(), "member")
	d.stand(temporary.Key.String(), "temporary")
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
	one, two, _, nodes := newNodeFixtures(t, withBridges(t))
	p := one.app.inproc["sticky"]
	id, _ := bridgeTo(t, one, nodes.self, "missing", "")
	pick := one.storedProvider(id)
	previous := &apppb.TurnVia{Node: nodes.self.String(), Agent: "gate"}
	candidates, choices := one.app.routerCandidates(one.ctx, pick, "", previous)
	request := router.RouteRequest{Candidates: candidates, Pick: candidateOf(pick, "").ID, Previous: viaCandidate(previous)}
	if choices[request.Pick] != nil {
		t.Fatal("unadvertised pick is executable")
	}
	decision, err := p.Decide(one.ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	selected := choices[decision.Candidate]
	if selected == nil || decision.Candidate != request.Previous {
		t.Fatalf("Sticky did not select healthy previous upstream: %+v", decision)
	}
	if _, _, err := two.app.engine(two.ctx, selected.provider.GetEngine(), selected.provider.GetEngineProvider()); err != nil {
		t.Fatalf("selected upstream cannot dispatch: %v", err)
	}
}

// Peer authorization and background sync also list Nodes. Arm the hook
// after startup so prepareRoute consumes it during capability discovery.
type discoverySticky struct {
	router.Router
	onInfo atomic.Pointer[func()]
}

func withDiscoverySticky(a *App) {
	a.inproc["sticky"] = &discoverySticky{Router: a.inproc["sticky"]}
}

func (r *discoverySticky) Info() router.RouterInfo {
	if f := r.onInfo.Swap(nil); f != nil {
		(*f)()
	}
	return r.Router.Info()
}

func TestRouterDisableDuringDiscovery(t *testing.T) {
	one, _, _, nodes := newNodeFixtures(t, withBridges(t), withDiscoverySticky)
	one.must("router.save", &apppb.SaveRouter{Router: "sticky"})
	id, _ := bridgeTo(t, one, nodes.self, "gate", "")
	pick := one.storedProvider(id)
	one.send(sidA, "hold")
	defer func() { one.app.agent("gate").(*caller).hold <- struct{}{} }()
	one.eventually("active turn", func() bool { one.app.mu.Lock(); defer one.app.mu.Unlock(); return one.app.active[sidA] != nil })
	disabled := make(chan error, 1)
	disable := func() {
		_, err := one.app.disablePlugin(one.ctx, keywire.Peer{Role: keywire.RoleMember}, mustMarshal(&apppb.DisablePlugin{Instance: "sticky"}))
		disabled <- err
	}
	one.app.inproc["sticky"].(*discoverySticky).onInfo.Store(&disable)
	u, err := one.app.routeBridge(one.ctx, pick, sidA, &apppb.BridgeTurn{})
	select {
	case disableErr := <-disabled:
		if disableErr != nil {
			t.Fatal(disableErr)
		}
	default:
		t.Fatalf("disable did not complete during discovery: %+v %v", u, err)
	}
	if err != nil || u == nil || u.provider != pick || u.router != "sticky" || u.decidedUs == 0 || u.fallback != routeDisabled {
		t.Fatalf("late disable: %+v %v", u, err)
	}
	if one.rows(routersName)["sticky"] != nil || loadedPlugins(t, one).stats.get("sticky").proto("sticky").Calls != 0 {
		t.Fatal("disabled instance published or invoked")
	}
}

func TestRouterSubscribersSeeReenabledSticky(t *testing.T) {
	f, cli := pluginFixture(t)
	ctx, cancel := context.WithTimeout(f.ctx, 3*time.Second)
	defer cancel()
	sub, err := f.srv.Watch(ctx, routersName, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sub.Close() }()
	read := func(deleted bool) {
		t.Helper()
		for {
			batch, err := sub.Next(ctx)
			if err != nil {
				t.Fatal(err)
			}
			for _, row := range batch.Rows {
				if row.ID == "sticky" && row.Deleted == deleted {
					return
				}
			}
		}
	}
	read(false)
	for _, method := range []string{pluginDisable, pluginEnableCommand} {
		if _, code := asCLI(t, f, cli, method, `{"instance":"sticky"}`); code != "" {
			t.Fatal(code)
		}
		read(method == pluginDisable)
	}
}

func TestRouterPreparationDeadline(t *testing.T) {
	for _, blocked := range []string{"discovery", "lifecycle"} {
		t.Run(blocked, func(t *testing.T) {
			one, _, _, nodes := newNodeFixtures(t, withBridges(t), delayDiscovery)
			one.must("router.save", &apppb.SaveRouter{Router: "sticky"})
			id, _ := bridgeTo(t, one, nodes.self, "gate", "")
			pick := one.storedProvider(id)
			one.send(sidA, "hold")
			agent := one.app.agent("gate").(*caller)
			one.eventually("agent entered turn", func() bool { return agent.n.Load() > 0 })
			defer close(agent.hold)
			if blocked == "discovery" {
				release := make(chan struct{})
				defer close(release)
				one.app.Nodes.(*delayedNodes).listBlocked.Store(&release)
			} else {
				one.app.routerMu.Lock()
				unlock := time.AfterFunc(2*time.Second, one.app.routerMu.Unlock)
				defer func() {
					if unlock.Stop() {
						one.app.routerMu.Unlock()
					}
				}()
			}
			start := time.Now()
			selected, err := one.app.routeBridge(one.ctx, pick, sidA, &apppb.BridgeTurn{})
			if err != nil || selected == nil || selected.provider != pick || selected.fallback == "" || time.Since(start) > time.Second {
				t.Fatalf("blocked %s: %+v %v after %v", blocked, selected, err, time.Since(start))
			}
			if blocked == "discovery" && selected.fallback != context.DeadlineExceeded.Error() {
				t.Fatalf("discovery fallback: %q", selected.fallback)
			}
		})
	}
}

type concurrentSticky struct {
	router.Router
	entered chan struct{}
}

func (r concurrentSticky) Decide(ctx context.Context, req router.RouteRequest) (router.RouteDecision, error) {
	select {
	case r.entered <- struct{}{}:
	case <-r.entered:
	case <-ctx.Done():
		return router.RouteDecision{}, ctx.Err()
	}
	return r.Router.Decide(ctx, req)
}

func TestRouterConcurrentSessions(t *testing.T) {
	one, _, _, nodes := newNodeFixtures(t, withBridges(t), func(a *App) {
		a.inproc["sticky"] = concurrentSticky{a.inproc["sticky"], make(chan struct{})}
	})
	one.must("router.save", &apppb.SaveRouter{Router: "sticky"})
	id, _ := bridgeTo(t, one, nodes.self, "gate", "")
	pick := one.storedProvider(id)
	results := make(chan error, 2)
	for _, session := range []string{sidA, sidB} {
		one.send(session, "hold")
		one.eventually("active turn", func() bool {
			one.app.mu.Lock()
			defer one.app.mu.Unlock()
			return one.app.active[session] != nil
		})
	}
	for _, session := range []string{sidA, sidB} {
		go func() {
			selected, err := one.app.routeBridge(one.ctx, pick, session, &apppb.BridgeTurn{})
			if err == nil && (selected == nil || selected.router != "sticky" || selected.fallback != "") {
				err = errors.New("concurrent sticky decision fell back")
			}
			results <- err
		}()
	}
	for range 2 {
		if err := <-results; err != nil {
			t.Error(err)
		}
	}
}

func TestRouterWriterDeadline(t *testing.T) {
	one, _, _, nodes := newNodeFixtures(t, withBridges(t))
	one.must("router.save", &apppb.SaveRouter{Router: "sticky"})
	id, _ := bridgeTo(t, one, nodes.self, "gate", "")
	pick := one.storedProvider(id)
	one.send(sidA, "hold")
	agent := one.app.agent("gate").(*caller)
	one.eventually("agent entered turn", func() bool { return agent.n.Load() > 0 })
	recordID := turnID(one.session(sidA).GetTurns())
	locked := make(chan struct{})
	release := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- one.srv.Update(one.ctx, func(tx state.Tx) error {
			if err := tx.Delete(routersName, "sticky"); err != nil {
				return err
			}
			close(locked)
			select {
			case <-release:
				return nil
			case <-time.After(2 * time.Second):
				return errors.New("route did not fall back while the writer was locked")
			}
		})
	}()
	select {
	case <-locked:
	case err := <-done:
		t.Fatal(err)
	}
	start := time.Now()
	selected, err := one.app.routeBridge(one.ctx, pick, sidA, &apppb.BridgeTurn{})
	close(release)
	if err != nil || selected == nil || selected.provider != pick || selected.fallback != context.DeadlineExceeded.Error() || time.Since(start) > 450*time.Millisecond {
		t.Fatalf("writer delayed fallback: %+v %v after %v", selected, err, time.Since(start))
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	one.eventually("writer drained", func() bool { return one.app.routerPreparing.Load() == 0 })
	if one.rows(routersName)["sticky"] != nil {
		t.Fatal("abandoned routing published router info after the writer released")
	}
	if via := one.turnAt(sidA, recordID).GetVia(); via != nil {
		t.Fatalf("abandoned routing published a turn route after the writer released: %v", via)
	}
	agent.hold <- struct{}{}
	one.waitIdle(sidA)
	completed := one.turnAt(sidA, recordID)
	via := completed.GetVia()
	if completed.GetEndedMs() == 0 || via.GetNode() != pick.Node || via.GetAgent() != pick.Engine || via.GetFallback() != context.DeadlineExceeded.Error() {
		t.Fatalf("completed turn lost the fallback: %v", via)
	}
}
