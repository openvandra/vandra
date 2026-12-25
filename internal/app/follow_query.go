package app

import (
	"context"
	"errors"
	"runtime"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
)

// QueryTimeout allows for a full follow wait plus transport overhead.
const QueryTimeout = maxFollowWait + 30*time.Second

// querySlots are the ordinary queries the Node answers at once, by its
// CPUs: each reads the store.
func querySlots() int { return min(240, max(8, 4*runtime.GOMAXPROCS(0))) }

// followSlots are the follows of each route waiting at once, by the
// Node's CPUs: each mostly waits, holding a goroutine and a watch. Both
// routes, the ordinary queries and the consensus group's batches fit the
// State's Querying, at most 1024.
func followSlots() int { return min(384, max(64, 16*runtime.GOMAXPROCS(0))) }

// queryWait is how long a query waits for a slot before it is told busy.
var queryWait = 10 * time.Second

// queuedPerSlot bounds the queries waiting for a slot, per slot: past
// them a burst is told busy at once rather than held, against filling the
// Node with waiting calls.
const queuedPerSlot = 4

// queryAdmission admits limit queries at once; one past them waits its
// turn for queryWait, told busy only then, or as its caller goes, or at
// once past limit*queuedPerSlot waiting. A forwarded follow holds an
// outer token.follow and an inner session.follow: each route has its own
// pool so an outer call cannot starve the inner one.
func queryAdmission(limit int, message string) state.Admit {
	return newQueryPool(limit, message).admit
}

type queryPool struct {
	slots, queued chan struct{}
	busy          *state.Rejection
}

func newQueryPool(limit int, message string) *queryPool {
	return &queryPool{
		slots:  make(chan struct{}, limit),
		queued: make(chan struct{}, limit*queuedPerSlot),
		busy:   &state.Rejection{Code: "busy", Message: message},
	}
}

func (p *queryPool) release() { <-p.slots }

func (p *queryPool) admit(ctx context.Context, _ keywire.Peer, _ string, _ int) (func(), error) {
	select {
	case p.slots <- struct{}{}:
		return p.release, nil
	default:
	}
	select {
	case p.queued <- struct{}{}:
		defer func() { <-p.queued }()
	default:
		return nil, p.busy
	}
	wait := time.NewTimer(queryWait)
	defer wait.Stop()
	select {
	case p.slots <- struct{}{}:
		return p.release, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-wait.C:
		return nil, p.busy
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
