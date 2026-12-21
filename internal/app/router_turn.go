package app

import (
	"context"
	"errors"
	"time"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/broker"
	"github.com/Bowl42/vandra/internal/apppb"
	"github.com/Bowl42/vandra/internal/router"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

var errRouterBusy = errors.New("bridge routing is already in progress")

// Keep process paths and plugin-provided text out of turn and stats records.
func routerFailure(err error) string {
	if errors.Is(err, broker.ErrOpen) || errors.Is(err, broker.ErrBusy) {
		return err.Error()
	}
	for _, known := range []error{router.ErrStart, router.ErrBusy, router.ErrClosed, router.ErrBackoff, router.ErrChanged, router.ErrRequest, router.ErrDecision, context.DeadlineExceeded, context.Canceled} {
		if errors.Is(err, known) {
			return known.Error()
		}
	}
	return "router failed"
}

// routeBridge chooses once per user turn. Tool continuations use the same
// upstream; the existing seed and bridge conversation code handles switching.
func (a *App) routeBridge(ctx context.Context, p *apppb.Provider, session string, in *apppb.BridgeTurn) (*routedUpstream, error) {
	a.mu.Lock()
	t := a.active[session]
	a.mu.Unlock()
	if t == nil {
		return nil, nil
	}
	if !t.routeMu.TryLock() {
		return nil, errRouterBusy
	}
	defer t.routeMu.Unlock()
	if t.routed {
		return t.upstream, nil
	}
	if t.reattach && t.record.GetVia() != nil {
		via := t.record.GetVia()
		t.upstream = &routedUpstream{provider: &apppb.Provider{Kind: apppb.ProviderKind_PROVIDER_KIND_BRIDGE, Node: via.GetNode(), Engine: via.GetAgent(), EngineProvider: via.GetProvider(), ExitId: via.GetExitId()}, model: via.GetModel()}
		t.routeVia.Store(proto.CloneOf(via))
		t.routed = true
		return t.upstream, nil
	}
	began := time.Now()
	var id string
	var settings *apppb.RouterSettings
	var previous *apppb.TurnVia
	err := a.srv.Update(ctx, func(tx state.Tx) error {
		s, err := loadSession(tx, session)
		if err != nil {
			return err
		}
		id = s.GetRouter()
		if id == "" {
			if settings, err = loadRouterSettings(tx); err != nil {
				return err
			}
		}
		if s.GetTurns() > 1 {
			record, _, err := loadTurn(tx, session, turnID(s.GetTurns()-1))
			if err != nil {
				return err
			}
			previous = record.GetVia()
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	rt, instance, why := a.routerFor(ctx, id)
	if settings != nil {
		rt, instance, why, id = a.defaultRouter(ctx, settings)
	}
	manual := func(why string) (*routedUpstream, error) {
		selected := &routedUpstream{provider: p, model: in.GetModel(), fallback: why, decidedUs: uint64(max(1, time.Since(began).Microseconds()))}
		if why != "" {
			selected.router = id
		}
		if err := a.srv.Update(ctx, func(tx state.Tx) error { return a.recordRouterVia(tx, session, t, selected) }); err != nil {
			return nil, err
		}
		t.routed = true
		t.upstream = selected
		return selected, nil
	}
	if rt == nil {
		return manual(why)
	}
	candidates, choices := a.routerCandidates(ctx, p, in.GetModel(), previous)
	// Order the final instance check, decision and publication with lifecycle changes.
	if instance {
		a.routerMu.Lock()
		defer a.routerMu.Unlock()
		rt, _, why = a.routerFor(ctx, id)
		if rt == nil {
			return manual(why)
		}
	}
	request := router.RouteRequest{Candidates: candidates, Pick: candidateOf(p, in.GetModel()).ID, Previous: viaCandidate(previous)}
	// Publish the exact capability snapshot used for this turn before sharing content.
	var info router.RouterInfo
	if err := a.srv.Update(ctx, func(tx state.Tx) error {
		info = rt.Info()
		return putMessage(tx, routersName, id, &apppb.RouterInfo{Id: id, Name: info.Name, Capabilities: info.Capabilities})
	}); err != nil {
		return nil, err
	}
	for _, capability := range info.Capabilities {
		if capability == "content" {
			request.Content, _ = protojson.Marshal(in)
		}
	}
	var decision router.RouteDecision
	if instance {
		stats := a.plugins.Load().stats.get(id)
		decision, err = broker.Call(ctx, &stats.broker, broker.Invocation{Method: broker.Route, Start: began}, func(call context.Context) (router.RouteDecision, error) {
			choice, err := rt.Decide(call, request)
			if err == nil && choices[choice.Candidate] == nil {
				return choice, broker.ErrInvalid
			}
			return choice, err
		})
	} else {
		decision, err = rt.Decide(ctx, request)
	}
	fallback := ""
	if err != nil {
		fallback = routerFailure(err)
		decision = router.RouteDecision{Candidate: request.Pick}
	}
	selected := choices[decision.Candidate]
	if err == nil && selected == nil {
		fallback = "router chose no candidate"
	}
	// An explicitly unreachable choice can use only its ordered fallbacks.
	for _, c := range candidates {
		if err == nil && c.ID == decision.Candidate && c.Reachable != nil && !*c.Reachable {
			fallback = "router choice unreachable"
			selected = nil
			for _, id := range decision.Fallbacks {
				found := false
				for _, fallback := range candidates {
					if fallback.ID == id && fallback.Reachable != nil && *fallback.Reachable {
						selected = choices[id]
						found = true
						break
					}
				}
				if found {
					break
				}
			}
			break
		}
	}
	if selected == nil {
		selected = choices[candidateOf(p, in.GetModel()).ID]
		if selected == nil {
			return nil, forbidden()
		}
	}
	selected = &routedUpstream{provider: selected.provider, model: selected.model, router: id, fallback: fallback}
	seen := map[string]bool{candidateOf(selected.provider, selected.model).ID: true}
	for _, id := range decision.Fallbacks {
		if u := choices[id]; u != nil && !seen[id] {
			selected.fallbacks = append(selected.fallbacks, u)
			seen[id] = true
		}
	}
	elapsed := max(time.Microsecond, time.Since(began))
	selected.decidedUs = uint64(elapsed.Microseconds())
	if instance {
		a.routeCounted(id, elapsed, err)
	}
	err = a.srv.Update(ctx, func(tx state.Tx) error {
		return a.recordRouterVia(tx, session, t, selected)
	})
	if err != nil {
		return nil, err
	}
	t.upstream = selected
	t.routed = true
	return selected, nil
}
func (a *App) recordRouterVia(tx state.Tx, session string, t *turn, u *routedUpstream) error {
	via := &apppb.TurnVia{Node: u.provider.GetNode(), Agent: u.provider.GetEngine(), Provider: u.provider.GetEngineProvider(), Model: u.model,
		Router: u.router, Fallback: u.fallback, DecidedUs: u.decidedUs}
	if err := nameExit(tx, via, u.provider.GetExitId()); err != nil {
		return err
	}
	t.routeVia.Store(via)
	r, ok, err := loadTurn(tx, session, t.record.GetId())
	if err != nil || !ok {
		return err
	}
	r.Via = proto.CloneOf(t.routeVia.Load())
	return saveTurn(tx, session, r)
}

func (t *turn) saveRecord(tx state.Tx, session string) error {
	r := proto.CloneOf(t.record)
	if via := t.routeVia.Load(); via != nil {
		r.Via = proto.CloneOf(via)
	}
	return saveTurn(tx, session, r)
}

// A refusal before any answer may advance through the router's bounded snapshot.
func (a *App) exitRouteFallback(ctx context.Context, session string, failed *apppb.Provider) (*routedUpstream, error) {
	a.mu.Lock()
	t := a.active[session]
	a.mu.Unlock()
	if t == nil {
		return nil, nil
	}
	t.routeMu.Lock()
	defer t.routeMu.Unlock()
	u := t.upstream
	if u == nil || u.provider.ExitId != failed.ExitId {
		return nil, nil
	}
	for len(u.fallbacks) > 0 {
		next := u.fallbacks[0]
		rest := u.fallbacks[1:]
		u = &routedUpstream{provider: next.provider, model: next.model, fallbacks: rest, router: u.router, decidedUs: u.decidedUs, fallback: "the router's earlier choice refused"}
		if u.provider.ExitId != "" && a.cachedExitEngines(ctx, u.provider.ExitId) == nil {
			continue
		}
		if err := a.srv.Update(ctx, func(tx state.Tx) error { return a.recordRouterVia(tx, session, t, u) }); err != nil {
			return nil, err
		}
		t.upstream = u
		return u, nil
	}
	return nil, nil
}
