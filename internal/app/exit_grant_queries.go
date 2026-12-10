package app

import (
	"context"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func (a *App) registerExitGrants(add func(error)) {
	add(a.srv.HandleUnlocked("exit.setParticipation", unlockedCommand(exitParticipationSetter{a}.Query), state.Members))
	add(a.srv.Handle("exit.setErrors", resultCommand(exitErrorsSetter{a}.Query), state.Members))
	for _, name := range []string{"exit.offer", "exit.revoke", "exit.setExpiry"} {
		add(a.srv.Handle(name, resultCommand(exitGrantQuery{a, name}.Query), state.Members))
	}
	add(a.srv.HandleQuery("exit.hostEngines", exitGrantQuery{a, "exit.hostEngines"}, state.Members))
	add(a.srv.HandleUnlocked("exit.add", a.addExitHandler, state.Members))
	add(a.srv.Handle("exit.remove", resultCommand(exitQuery{a, "exit.remove"}.Query), state.Members))
	add(a.srv.HandleQuery("exit.status", exitQuery{a, "exit.status"}, state.Members))
	add(a.srv.HandleQuery("exit.shared", exitQuery{a, "exit.shared"}, state.Nodes))
}

type exitGrantQuery struct {
	a    *App
	name string
}

func (q exitGrantQuery) Query(ctx context.Context, peer keywire.Peer, args []byte) ([]byte, error) {
	if err := q.a.networkSettingsAuthority(peer); err != nil {
		return nil, err
	}
	if q.name == "exit.hostEngines" {
		return q.a.hostedExitEngines(ctx)
	}
	if q.name == "exit.offer" {
		req := &apppb.CreateExitOffer{}
		if proto.Unmarshal(args, req) != nil {
			return nil, invalid("malformed Exit offer")
		}
		code, err := q.a.createExitOffer(ctx, req)
		if err != nil {
			return nil, err
		}
		return proto.Marshal(&apppb.ExitOfferCode{Code: string(code)})
	}
	if q.name == "exit.setExpiry" {
		req := &apppb.SetExitGrantExpiry{}
		if proto.Unmarshal(args, req) != nil {
			return nil, invalid("malformed Exit grant expiry")
		}
		return nil, q.a.setExitGrantExpiry(ctx, req)
	}
	req := &apppb.RevokeExitGrant{}
	if proto.Unmarshal(args, req) != nil || len(req.Id) != 16 {
		return nil, invalid("invalid Exit grant id")
	}
	if q.a.ExitHost == nil {
		return nil, exitUnavailable()
	}
	if err := q.a.ExitHost.Revoke(ctx, req.Id); err != nil {
		return nil, err
	}
	return nil, q.a.refreshExitGrants(ctx)
}
