package app

import (
	"context"
	"errors"
	"sync"
	"time"

	keywire "github.com/Bowl42/keywire/go"
	"github.com/Bowl42/vandra/internal/apppb"
)

// A router is asked within a turn, which must not wait on every Node of
// the Network each time: what each Node offers is kept for a while.
const (
	candidatesFresh  = 5 * time.Second
	candidatesFailed = 5 * time.Second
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
	refreshing map[keywire.NodeID]bool
}

var errOfferPending = errors.New("router: no current offer")

// A turn never waits for remote discovery. Expired offers cannot authorize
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
	if !c.refreshing[node] && len(c.refreshing) < maxCachedNodes {
		if c.refreshing == nil {
			c.refreshing = make(map[keywire.NodeID]bool)
		}
		c.refreshing[node] = true
		a.turns.Go(func() { a.refreshOffer(context.WithoutCancel(ctx), node) })
	}
	return nil, errOfferPending
}

func (a *App) refreshOffer(parent context.Context, node keywire.NodeID) {
	ctx, cancel := context.WithTimeout(parent, 500*time.Millisecond)
	defer cancel()
	engines, err := a.enginesOf(ctx, node)
	c := &a.offers
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.refreshing, node)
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
	c.of[node] = cachedOffer{at: time.Now(), engines: engines, err: err}
}
