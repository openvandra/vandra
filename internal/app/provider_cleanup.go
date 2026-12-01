package app

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const cleanupFirst = 5 * time.Second
const cleanupMax = 2 * time.Minute

type providerCleaner struct{ a *App }

func (q providerCleaner) Query(ctx context.Context, peer keywire.Peer, args []byte) ([]byte, error) {
	if !q.a.networkNode(peer) {
		return nil, &state.Rejection{Code: "forbidden", Message: "only the Network's Nodes clean up moved providers"}
	}
	m := new(apppb.DeleteProvider)
	if proto.Unmarshal(args, m) != nil {
		return nil, invalid("malformed query")
	}
	err := q.a.srv.Update(ctx, func(tx state.Tx) error {
		p, err := loadProvider(tx, m.GetId())
		// A previous attempt may have committed without its answer arriving.
		if isNotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := checkProviderRevision(p, m.GetExpected()); err != nil {
			return err
		}
		if source := p.GetMoveSource(); source != nil {
			if q.a.cleanupSourcePresent(source) {
				return &state.Rejection{Code: "pending", Message: "this provider still has source cleanup pending"}
			}
			p.MoveSource = nil
			if err := putMessage(tx, providers, p.GetId(), p); err != nil {
				return err
			}
		}
		return q.a.deleteProvider(tx, m)
	})
	return nil, err
}

type providerCleanupRetry struct {
	source *apppb.ProviderMoveSource
	next   time.Time
	delay  time.Duration
}

func (a *App) providerCleanupLoop(ctx context.Context) {
	if a.Nodes == nil || a.Secrets == "" {
		return
	}
	retries := map[string]providerCleanupRetry{}
	tick := time.NewTicker(cleanupFirst)
	defer tick.Stop()
	for {
		_ = a.cleanupProviderSources(ctx, retries, time.Now())
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-a.providerCleanup:
		}
	}
}

// Pending cleanup is stored on at most maxProviders rows. Backoff state
// is bounded by those rows too, and restarts never lose the cleanup intent.
func (a *App) cleanupProviderSources(ctx context.Context, retries map[string]providerCleanupRetry, now time.Time) error {
	pending := map[string]*apppb.ProviderMoveSource{}
	if err := a.eachEntity(ctx, providers, func(b []byte) {
		p := new(apppb.Provider)
		if proto.Unmarshal(b, p) == nil && p.GetMoveSource() != nil && len(pending) < maxProviders {
			pending[p.GetId()] = p.GetMoveSource()
		}
	}); err != nil {
		return err
	}
	for id := range retries {
		if pending[id] == nil {
			delete(retries, id)
		}
	}
	for id, source := range pending {
		// Roster removal ends an intent even while its retry is backed off.
		if !a.cleanupSourcePresent(source) {
			if a.clearProviderSource(ctx, id, source) {
				delete(retries, id)
			}
			continue
		}
		retry := retries[id]
		if !proto.Equal(retry.source, source) {
			retry = providerCleanupRetry{source: source}
		}
		if now.Before(retry.next) {
			continue
		}
		if a.tryProviderCleanup(ctx, id, source) {
			delete(retries, id)
			continue
		}
		if retry.delay == 0 {
			retry.delay = cleanupFirst
		} else {
			retry.delay = min(retry.delay*2, cleanupMax)
		}
		retry.next = now.Add(retry.delay)
		retries[id] = retry
	}
	return nil
}

func (a *App) tryProviderCleanup(ctx context.Context, id string, source *apppb.ProviderMoveSource) bool {
	current := false
	if err := a.srv.Update(ctx, func(tx state.Tx) error {
		p, err := loadProvider(tx, id)
		if isNotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		current = proto.Equal(p.GetMoveSource(), source)
		return nil
	}); err != nil {
		return false
	}
	if !current {
		return true
	}
	node, ok := parseNodeID(source.GetNode())
	if !ok {
		return false
	}
	ask, cancel := context.WithTimeout(ctx, syncTimeout)
	defer cancel()
	cl, err := a.Nodes.Client(ask, node)
	if err != nil {
		return false
	}
	_, err = cl.Query(ask, "provider.cleanup", mustMarshal(&apppb.DeleteProvider{Id: source.GetId(), Expected: source.GetRevision()}))
	var failure *state.Failure
	if err != nil && (!errors.As(err, &failure) || failure.Code != "conflict") {
		return false
	}
	return a.clearProviderSource(ctx, id, source)
}

func (a *App) cleanupSourcePresent(source *apppb.ProviderMoveSource) bool {
	node, ok := parseNodeID(source.GetNode())
	return ok && a.Nodes != nil && slices.ContainsFunc(a.Nodes.Others(), func(n NodeInfo) bool { return n.ID == node })
}

func (a *App) clearProviderSource(ctx context.Context, id string, source *apppb.ProviderMoveSource) bool {
	return a.srv.Update(ctx, func(tx state.Tx) error {
		p, err := loadProvider(tx, id)
		if isNotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if !proto.Equal(p.GetMoveSource(), source) {
			return nil
		}
		p.MoveSource = nil
		return putMessage(tx, providers, id, p)
	}) == nil
}
