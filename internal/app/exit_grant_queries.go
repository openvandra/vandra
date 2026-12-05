package app

import (
	"context"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func (a *App) registerExitGrants(add func(error)) {
	add(a.srv.HandleQuery("exit.participation.set", exitParticipationSetter{a}, state.Members))
	add(a.srv.HandleQuery("exit.errors.set", exitErrorsSetter{a}, state.Members))
	for _, name := range []string{"exit.offer", "exit.revoke", "exit.expiry", "exit.host.engines"} {
		add(a.srv.HandleQuery(name, exitGrantQuery{a, name}, state.Members))
	}
	for _, name := range []string{"exit.add", "exit.redeem", "exit.remove", "exit.status"} {
		add(a.srv.HandleQuery(name, exitQuery{a, name}, state.Members))
	}
	add(a.srv.HandleQuery("exits.shared", exitQuery{a, "exits.shared"}, state.Nodes))
}

type exitGrantQuery struct {
	a    *App
	name string
}

func (q exitGrantQuery) Query(ctx context.Context, peer keywire.Peer, args []byte) ([]byte, error) {
	if err := q.a.networkSettingsAuthority(peer); err != nil {
		return nil, err
	}
	if q.name == "exit.host.engines" {
		return q.a.hostedExitEngines(ctx)
	}
	if q.name == "exit.offer" {
		req := &apppb.CreateExitOffer{}
		if proto.Unmarshal(args, req) != nil {
			return nil, invalid("malformed Exit offer")
		}
		return q.a.createExitOffer(ctx, req)
	}
	if q.name == "exit.expiry" {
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
