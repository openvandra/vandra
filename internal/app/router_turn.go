package app

import (
	"context"
	"errors"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
	"github.com/Bowl42/vandra/internal/router"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

var errRouterBusy = errors.New("bridge routing is already in progress")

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
	var id string
	var previous *apppb.TurnVia
	err := a.srv.Update(ctx, func(tx state.Tx) error {
		s, err := loadSession(tx, session)
		if err != nil {
			return err
		}
		id = s.GetRouter()
		if id == "" {
			d, err := loadRouterSettings(tx)
			if err != nil {
				return err
			}
			id = d.GetRouter()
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
	plugin := a.Routers[id]
	if plugin == nil {
		selected := &routedUpstream{provider: p, model: in.GetModel()}
		if err := a.srv.Update(ctx, func(tx state.Tx) error { return a.recordRouterVia(tx, session, t, selected) }); err != nil {
			return nil, err
		}
		t.routed = true
		t.upstream = selected
		return selected, nil
	}
	candidates, choices := a.routerCandidates(ctx, p, in.GetModel(), previous)
	request := router.RouteRequest{Candidates: candidates, Pick: candidateOf(p, in.GetModel()).ID, Previous: viaCandidate(previous)}
	// Publish the exact capability snapshot used for this turn before sharing content.
	var info router.RouterInfo
	if err := a.srv.Update(ctx, func(tx state.Tx) error {
		info = plugin.Info()
		return putMessage(tx, routersName, id, &apppb.RouterInfo{Id: id, Name: info.Name, Capabilities: info.Capabilities})
	}); err != nil {
		return nil, err
	}
	for _, capability := range info.Capabilities {
		if capability == "content" {
			request.Content, _ = protojson.Marshal(in)
		}
	}
	decision := plugin.Route(ctx, request)
	selected := choices[decision.Candidate]
	// An explicitly unreachable choice can use only its ordered fallbacks.
	for _, c := range candidates {
		if c.ID == decision.Candidate && c.Reachable != nil && !*c.Reachable {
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
	t.routeVia.Store(&apppb.TurnVia{Node: u.provider.GetNode(), Agent: u.provider.GetEngine(), Provider: u.provider.GetEngineProvider(), Model: u.model, ExitId: u.provider.GetExitId()})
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
