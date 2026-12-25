package app

import (
	"context"
	"errors"
	"sync"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// A router is asked within a turn, which must not wait on every Node of
// the Network each time: what each Node offers is kept for a while.
const (
	routerOfferTimeout = 500 * time.Millisecond
	candidatesFresh    = 5 * time.Second
	candidatesFailed   = 5 * time.Second
	// maxCachedNodes bounds the Nodes whose offer is kept; past it the
	// oldest is dropped.
	maxCachedNodes = 256
)

type cachedOffer struct {
	at      time.Time
	engines *apppb.Engines
	err     error
}

// offerCache keeps what each Node last said it offers.
type offerCache struct {
	mu         sync.Mutex
	of         map[keywire.NodeID]cachedOffer
	refreshing map[keywire.NodeID]chan struct{}
}

var errOfferPending = errors.New("router: no current offer")

// Routing never waits for remote discovery. Expired offers cannot authorize
// a provider while a refresh is pending.
func (a *App) cachedEnginesOf(ctx context.Context, node keywire.NodeID) (*apppb.Engines, error) {
	if _, self := a.self(); node == self {
		return a.engines(ctx), nil
	}
	c := &a.offers
	c.mu.Lock()
	defer c.mu.Unlock()
	if o, ok := c.of[node]; ok {
		ttl := candidatesFresh
		if o.err != nil {
			ttl = candidatesFailed
		}
		if time.Since(o.at) < ttl {
			return o.engines, o.err
		}
	}
	a.startOfferRefresh(context.WithoutCancel(ctx), node)
	return nil, errOfferPending
}

// The caller holds offers.mu. Turns and background maintenance share one
// outstanding request per Node and the same global limit.
func (a *App) startOfferRefresh(parent context.Context, node keywire.NodeID) <-chan struct{} {
	c := &a.offers
	if done := c.refreshing[node]; done != nil || len(c.refreshing) >= maxCachedNodes {
		return done
	}
	if c.refreshing == nil {
		c.refreshing = make(map[keywire.NodeID]chan struct{})
	}
	done := make(chan struct{})
	c.refreshing[node] = done
	started := time.Now()
	a.turns.Go(func() {
		ctx, cancel := context.WithDeadline(parent, started.Add(routerOfferTimeout))
		defer cancel()
		engines, err := a.enginesOf(ctx, node)
		c.mu.Lock()
		defer c.mu.Unlock()
		defer close(done)
		delete(c.refreshing, node)
		// Opening a bridge may have supplied a newer, verified listing.
		if c.of[node].at.After(started) || parent.Err() != nil {
			return
		}
		c.store(node, cachedOffer{at: time.Now(), engines: engines, err: err})
	})
	return done
}

// A short first answer can straddle expiry between maintenance passes.
// Wait only if the listing could expire before a bounded refresh ends.
// Never extend an unverified listing.
func (a *App) renewAnswerOffer(ctx context.Context, session string, use *bridgeUse, node keywire.NodeID) {
	deadline := time.Now().Add(routerOfferTimeout)
	a.mu.Lock()
	active := a.bridgeUsers[session] == use
	run := a.runCtx
	a.mu.Unlock()
	if !active || ctx.Err() != nil || run == nil || run.Err() != nil {
		return
	}
	c := &a.offers
	c.mu.Lock()
	o, ok := c.of[node]
	if !ok || o.err != nil || time.Since(o.at) < candidatesFresh/3 {
		c.mu.Unlock()
		return
	}
	// The first HTTP caller owns only its wait. Other sessions and
	// maintenance may still need the listing after that caller leaves.
	done := a.startOfferRefresh(run, node)
	c.mu.Unlock()
	if done == nil || time.Until(o.at.Add(candidatesFresh)) > routerOfferTimeout {
		return
	}
	timer := time.NewTimer(time.Until(deadline))
	defer timer.Stop()
	select {
	case <-done:
	case <-ctx.Done():
	case <-run.Done():
	case <-timer.C:
	}
}

func (c *offerCache) remember(node keywire.NodeID, o cachedOffer) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.store(node, o)
}

func (c *offerCache) store(node keywire.NodeID, offer cachedOffer) {
	if c.of == nil {
		c.of = map[keywire.NodeID]cachedOffer{}
	}
	if _, held := c.of[node]; !held && len(c.of) >= maxCachedNodes {
		var oldest keywire.NodeID
		first := true
		for id, o := range c.of {
			if first || o.at.Before(c.of[oldest].at) {
				oldest, first = id, false
			}
		}
		delete(c.of, oldest)
	}
	c.of[node] = offer
}

// OpenBridge seeds new bridges. Also cover restored and shared bridges,
// even when there are no turns between successive listing expirations.
func (a *App) routerOfferLoop(ctx context.Context) {
	if a.Nodes == nil {
		return
	}
	tick := time.NewTicker(candidatesFresh / 3)
	defer tick.Stop()
	for {
		a.refreshBridges(ctx)
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (a *App) refreshBridges(ctx context.Context) {
	_, self := a.self()
	targets := map[keywire.NodeID]bool{}
	// A router may have dispatched directly from an advertised offer.
	// Give answering Nodes priority over idle saved bridges. Release the
	// session lock before reading providers or starting network work.
	a.mu.Lock()
	for _, use := range a.bridgeUsers {
		for id := range use.pending {
			targets[id] = true
			if len(targets) == maxCachedNodes {
				break
			}
		}
		if len(targets) == maxCachedNodes {
			break
		}
	}
	for _, use := range a.bridgeUsers {
		if len(targets) == maxCachedNodes {
			break
		}
		if id := use.answered; id != self && id != (keywire.NodeID{}) {
			targets[id] = true
		}
	}
	a.mu.Unlock()
	_ = a.eachEntity(ctx, providers, func(b []byte) {
		p := &apppb.Provider{}
		if proto.Unmarshal(b, p) != nil || p.Kind != apppb.ProviderKind_PROVIDER_KIND_BRIDGE || p.ExitId != "" {
			return
		}
		if node, ok := parseNodeID(p.Node); ok && node != self && len(targets) < maxCachedNodes {
			targets[node] = true
		}
	})
	if len(targets) == 0 {
		return
	}
	for _, peer := range a.Nodes.Others() {
		if !targets[peer.ID] {
			continue
		}
		c := &a.offers
		c.mu.Lock()
		if time.Since(c.of[peer.ID].at) >= candidatesFresh/3 {
			a.startOfferRefresh(ctx, peer.ID)
		}
		c.mu.Unlock()
	}
}
