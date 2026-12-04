package exit

import (
	"context"
	"slices"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
	"github.com/Bowl42/vandra/internal/bridge"
	"google.golang.org/protobuf/proto"
)

func (h Server) ServeRemote(ctx context.Context, peer keywire.Peer, payload []byte, ch state.Channel) error {
	if err := h.Grants.Peer(peer); err != nil {
		return err
	}
	open := &apppb.EngineOpen{}
	if err := proto.Unmarshal(payload, open); err != nil {
		return &state.Rejection{Code: "invalid", Message: "malformed bridge"}
	}
	if err := h.Grants.Open(peer, open); err != nil {
		return err
	}
	ctx, finish, err := h.Grants.Begin(ctx, peer, open)
	if err != nil {
		return err
	}
	var usage *apppb.BridgeUsage
	defer func() { finish(usage) }()
	e, engine, err := h.Resolve(ctx, open.GetAgent(), open.GetProvider())
	if err != nil {
		return err
	}
	b, err := bridge.ReadChunked(ctx, ch, 32<<20)
	if err != nil {
		return err
	}
	turn := &apppb.BridgeTurn{}
	if err := proto.Unmarshal(b, turn); err != nil {
		return &state.Rejection{Code: "invalid", Message: "malformed turn"}
	}
	// Own sign-in models are bounded by the advertised catalog. Endpoint
	// providers may accept arbitrary model IDs when they declare no model list.
	if peer.Role == keywire.RoleGuest && turn.Model != "" {
		offered := false
		if engine == nil {
			models := h.Catalog.Models(ctx)[open.Agent]
			offered = len(models) == 0 || slices.ContainsFunc(models, func(m *apppb.Model) bool { return m.Id == turn.Model })
		} else {
			offered = len(engine.Models) == 0 || slices.Contains(engine.Models, turn.Model)
		}
		if !offered {
			return &state.Rejection{Code: "forbidden", Message: "model is not offered"}
		}
	}
	caller := bridge.BridgeCaller{Node: peer.Node.String(), Session: open.GetSession(),
		Limits: h.Limits.BridgeLimits(open.GetAgent(), engine)}
	if peer.Role == keywire.RoleGuest {
		caller.Node = peer.Key.String()
		if caller.Session != "" {
			caller.Session = "exit:" + peer.Key.String() + ":" + caller.Session
		}
	}
	if caller.Session != "" {
		caller.Seed = func(ctx context.Context) (*apppb.BridgeSeed, error) {
			b, err := proto.Marshal(&apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Seed{Seed: true}})
			if err != nil {
				return nil, err
			}
			if err := bridge.WriteChunked(ctx, ch, b); err != nil {
				return nil, err
			}
			if b, err = bridge.ReadChunked(ctx, ch, 16<<20+4096); err != nil {
				return nil, err
			}
			seed := &apppb.BridgeSeed{}
			return seed, proto.Unmarshal(b, seed)
		}
	}
	err = e.Serve(ctx, caller, engine, turn, func(ev *apppb.BridgeEvent) error {
		if peer.Role == keywire.RoleGuest {
			ev = guestEngineEvent(ev)
		}
		if ev.GetUsage() != nil {
			usage = proto.CloneOf(ev.GetUsage())
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		b, err := proto.Marshal(ev)
		if err != nil {
			return err
		}
		return bridge.WriteChunked(ctx, ch, b)
	})
	if err != nil && peer.Role == keywire.RoleGuest {
		return &state.Rejection{Code: "failed", Message: "the Exit engine could not answer this turn"}
	}
	return err
}

// Engine diagnostics may contain host paths, endpoints or credentials. Keep
// errors generic for grantees and carry only the declared usage fields.
func guestEngineEvent(event *apppb.BridgeEvent) *apppb.BridgeEvent {
	event = proto.CloneOf(event)
	event.ProtoReflect().SetUnknown(nil)
	if usage := event.GetUsage(); usage != nil {
		usage.ProtoReflect().SetUnknown(nil)
	}
	if failure := event.GetError(); failure != nil {
		failure.ProtoReflect().SetUnknown(nil)
		failure.Message = "the Exit engine could not answer this turn"
	}
	return event
}
