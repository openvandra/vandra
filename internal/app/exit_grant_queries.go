package app

import (
	"context"

	keywire "github.com/Bowl42/keywire/go"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func (a *App) registerExitGrants(r *catalogued) {
	r.HandleUnlocked("exit.setParticipation", unlockedCommand(exitParticipationSetter{a}.Query))
	r.Handle("exit.setErrors", resultCommand(exitErrorsSetter{a}.Query))
	for _, name := range []string{"exit.offer", "exit.revoke", "exit.setExpiry"} {
		r.Handle(name, resultCommand(exitGrantQuery{a, name}.Query))
	}
	r.HandleQuery("exit.hostEngines", exitGrantQuery{a, "exit.hostEngines"})
	r.HandleUnlocked("exit.add", a.addExitHandler)
	r.Handle("exit.remove", resultCommand(exitQuery{a, "exit.remove"}.Query))
	r.HandleQuery("exit.status", exitQuery{a, "exit.status"})
	r.HandleQuery("exit.shared", exitQuery{a, "exit.shared"})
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
