package exit

import (
	"context"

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
	return e.Serve(ctx, caller, engine, turn, func(ev *apppb.BridgeEvent) error {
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
}
