package app

import (
	"context"
	"errors"
	"time"

	keywire "github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
)

const (
	// QueryTimeout allows for a full follow wait plus transport overhead.
	QueryTimeout = maxFollowWait + 30*time.Second
	followSlots  = 64
)

// A forwarded follow holds an outer token.follow and an inner session.follow.
// Give each route its own pool so an outer call cannot starve the inner one.
func queryAdmission(limit int, message string) state.Admit {
	slots := make(chan struct{}, limit)
	return func(context.Context, keywire.Peer, string, int) (func(), error) {
		select {
		case slots <- struct{}{}:
			return func() { <-slots }, nil
		default:
			return nil, &state.Rejection{Code: "busy", Message: message}
		}
	}
}

type sessionFollower struct{ a *App }

func (f sessionFollower) Query(ctx context.Context, peer keywire.Peer, args []byte) ([]byte, error) {
	return f.a.followSession(ctx, peer, args)
}

func (r *catalogued) registerFollow(a *App) {
	r.HandleQuery(followSessionQuery, sessionFollower{a})
	r.HandleQuery(tokenFollowQuery, tokenForwarder{a, tokenFollowQuery})
	// Reject before keywire looks up or reserves an outcome, even for a replay.
	r.add(r.srv.Handle(followSessionQuery, func(context.Context, state.Call) error {
		return followUpgrade()
	}, state.Nodes|state.Members, state.WithAdmit(func(context.Context, keywire.Peer, string, int) (func(), error) {
		return nil, followUpgrade()
	})))
}

func followUpgrade() *state.Rejection {
	return &state.Rejection{Code: "upgrade_required", Message: "session.follow is now a query. Upgrade the calling client or Node to use it."}
}

func remoteFollow(ctx context.Context, cl *state.Client, name string, args []byte) ([]byte, error) {
	b, err := cl.Query(ctx, name, args)
	var f *state.Failure
	if errors.As(err, &f) && f.Code == "not_found" && f.Message == "no query named "+name {
		return nil, &state.Failure{Code: "upgrade_required", Message: "Upgrade the destination Node to support session.follow queries."}
	}
	return b, err
}
