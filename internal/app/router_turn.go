package app

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/broker"
	"github.com/openvandra/vandra/internal/apppb"
	"github.com/openvandra/vandra/internal/router"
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
	began := time.Now()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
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
	decisionCtx, cancel := context.WithDeadline(ctx, began.Add(broker.RouteBudget))
	defer cancel()
	var id string
	var settings *apppb.RouterSettings
	var previous *apppb.TurnVia
	err := a.routeUpdate(decisionCtx, func(tx state.Tx) error {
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
	manual := func(why string) (*routedUpstream, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		selected := &routedUpstream{provider: p, model: in.GetModel(), fallback: why, decidedUs: uint64(max(1, time.Since(began).Microseconds()))}
		if why != "" {
			selected.router = id
		}
		via := selected.via()
		err := a.routeUpdate(decisionCtx, func(tx state.Tx) error {
			return recordRouterVia(tx, session, t, via)
		})
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if !routeWaitFailed(err) {
				return nil, err
			}
			selected.fallback = routerFailure(err)
			selected.decidedUs = uint64(max(1, time.Since(began).Microseconds()))
			// The ordinary turn save will persist the winning fallback.
			via = selected.via()
		}
		t.routeVia.Store(via)
		t.routed = true
		t.upstream = selected
		return selected, nil
	}
	if routeWaitFailed(err) {
		return manual(routerFailure(err))
	}
	if err != nil {
		return nil, err
	}
	prepared, err := a.prepareRoute(decisionCtx, id, settings, p, in, previous)
	if err != nil {
		return manual(routerFailure(err))
	}
	id = prepared.id
	rt, instance, why := prepared.router, prepared.instance, prepared.why
	if rt == nil {
		return manual(why)
	}
	request, choices, info := prepared.request, prepared.choices, prepared.info
	candidates := request.Candidates
	if choices[request.Pick] == nil && decisionCtx.Err() != nil {
		return nil, forbidden()
	}
	// Order the final instance check, decision and publication with lifecycle changes.
	if instance {
		if !a.routerMu.TryRLock() {
			if choices[request.Pick] == nil {
				return nil, forbidden()
			}
			return manual(routerFailure(broker.ErrBusy))
		}
		defer a.routerMu.RUnlock()
		rt, _, why = a.routerFor(decisionCtx, id)
		if rt == nil {
			return manual(why)
		}
	}
	// Publish the exact capability snapshot used for this turn before sharing content.
	if err := a.routeUpdate(decisionCtx, func(tx state.Tx) error {
		return putMessage(tx, routersName, id, &apppb.RouterInfo{Id: id, Name: info.Name, Capabilities: info.Capabilities})
	}); err != nil {
		if routeWaitFailed(err) && choices[request.Pick] != nil {
			return manual(routerFailure(err))
		}
		return nil, err
	}
	var decision router.RouteDecision
	if instance {
		stats := a.plugins.Load().stats.get(id)
		decision, err = broker.Call(decisionCtx, &stats.broker, broker.Invocation{Method: broker.Route, Start: began}, func(call context.Context) (router.RouteDecision, error) {
			choice, err := rt.Decide(call, request)
			if err == nil && choices[choice.Candidate] == nil {
				return choice, broker.ErrInvalid
			}
			return choice, err
		})
	} else {
		decision, err = rt.Decide(decisionCtx, request)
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
	via := selected.via()
	commitErr := a.routeUpdate(decisionCtx, func(tx state.Tx) error {
		return recordRouterVia(tx, session, t, via)
	})
	if commitErr == nil {
		t.routeVia.Store(via)
	}
	if instance {
		if commitErr != nil {
			elapsed, err = time.Since(began), commitErr
		}
		a.routeCounted(id, elapsed, err)
	}
	if routeWaitFailed(commitErr) && choices[request.Pick] != nil {
		return manual(routerFailure(commitErr))
	}
	if commitErr != nil {
		return nil, commitErr
	}
	t.upstream = selected
	t.routed = true
	return selected, nil
}

func routeWaitFailed(err error) bool {
	return errors.Is(err, context.DeadlineExceeded) || errors.Is(err, broker.ErrBusy)
}

// State.Update waits for the writer before consulting its context. Share the
// discovery limit with those waits. The unbuffered handoff ensures an abandoned
// waiter cannot access the turn or stage writes after the caller falls back.
func (a *App) routeUpdate(ctx context.Context, update func(state.Tx) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if a.routerPreparing.Add(1) > broker.Slots {
		a.routerPreparing.Add(-1)
		return broker.ErrBusy
	}
	acquired := make(chan struct{})
	finished := make(chan error, 1)
	a.turns.Go(func() {
		err := a.srv.Update(ctx, func(tx state.Tx) error {
			select {
			case acquired <- struct{}{}:
			case <-ctx.Done():
				return ctx.Err()
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			if end, ok := ctx.Deadline(); ok && !time.Now().Before(end) {
				return context.DeadlineExceeded
			}
			return update(tx)
		})
		a.routerPreparing.Add(-1)
		finished <- err
	})
	select {
	case <-ctx.Done():
		return ctx.Err()
	case err := <-finished:
		return err
	case <-acquired:
		// A transaction in progress owns its result until commit or rollback.
		return <-finished
	}
}

func (u *routedUpstream) via() *apppb.TurnVia {
	return &apppb.TurnVia{Node: u.provider.GetNode(), Agent: u.provider.GetEngine(), Provider: u.provider.GetEngineProvider(), Model: u.model,
		Router: u.router, Fallback: u.fallback, DecidedUs: u.decidedUs, ExitId: u.provider.GetExitId()}
}

func recordRouterVia(tx state.Tx, session string, t *turn, via *apppb.TurnVia) error {
	if err := nameExit(tx, via, via.ExitId); err != nil {
		return err
	}
	r, ok, err := loadTurn(tx, session, t.record.GetId())
	if err != nil || !ok {
		return err
	}
	r.Via = via
	return saveTurn(tx, session, r)
}

func (t *turn) saveRecord(tx state.Tx, session string) error {
	// A route can commit before its caller publishes routeVia. Read under
	// the same writer lock as this save, including for exit replacements.
	stored, _, err := loadTurn(tx, session, t.record.GetId())
	if err != nil {
		return err
	}
	r := proto.CloneOf(t.record)
	// The agent's receipt is given beside whatever else changes t's record.
	if id := stored.GetReceipt(); id != "" {
		r.Receipt = id
	}
	if via := stored.GetVia(); via != nil && !proto.Equal(via, r.Via) {
		r.Via = via
	} else if via := t.routeVia.Load(); via != nil {
		// A timed-out decision may still have only the initial provider on disk.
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
		via := u.via()
		if err := a.srv.Update(ctx, func(tx state.Tx) error { return recordRouterVia(tx, session, t, via) }); err != nil {
			return nil, err
		}
		t.routeVia.Store(via)
		t.upstream = u
		return u, nil
	}
	return nil, nil
}

type routeInput struct {
	id, why  string
	router   router.Router
	instance bool
	request  router.RouteRequest
	choices  map[string]*routedUpstream
	info     router.RouterInfo
}

// Local engine discovery can block outside context-aware code. Keep its slot
// until it actually returns, even when the turn has already fallen back.
func (a *App) prepareRoute(ctx context.Context, id string, settings *apppb.RouterSettings, pick *apppb.Provider, in *apppb.BridgeTurn, previous *apppb.TurnVia) (routeInput, error) {
	if err := ctx.Err(); err != nil {
		return routeInput{}, err
	}
	if a.routerPreparing.Add(1) > broker.Slots {
		a.routerPreparing.Add(-1)
		return routeInput{}, broker.ErrBusy
	}
	model := in.GetModel()
	// The bridge may rewrite the turn as soon as we fall back. Only
	// external routers can request content.
	var content *apppb.BridgeTurn
	if len(a.Routers) != 0 {
		content = proto.CloneOf(in)
	}
	ready := make(chan routeInput, 1)
	a.turns.Go(func() {
		input := routeInput{id: id}
		defer func() {
			a.routerPreparing.Add(-1)
			ready <- input
		}()
		if settings != nil {
			input.router, input.instance, input.why, input.id = a.defaultRouter(ctx, settings)
		} else {
			input.router, input.instance, input.why = a.routerFor(ctx, id)
		}
		if input.router == nil || ctx.Err() != nil {
			return
		}
		candidates, choices := a.routerCandidates(ctx, pick, model, previous)
		if ctx.Err() != nil {
			return
		}
		request := router.RouteRequest{Candidates: candidates, Pick: candidateOf(pick, model).ID, Previous: viaCandidate(previous)}
		input.info = input.router.Info()
		if content != nil && slices.Contains(input.info.Capabilities, "content") {
			request.Content, _ = protojson.Marshal(content)
		}
		input.request, input.choices = request, choices
	})
	select {
	case input := <-ready:
		return input, ctx.Err()
	case <-ctx.Done():
		return routeInput{}, ctx.Err()
	}
}
