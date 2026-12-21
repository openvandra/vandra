package app

import (
	"context"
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
	mu     sync.Mutex
	of     map[keywire.NodeID]cachedOffer
	misses int
}

// cachedEnginesOf is enginesOf, answered from what node said lately.
func (a *App) cachedEnginesOf(ctx context.Context, node keywire.NodeID) (*apppb.Engines, error) {
	if _, self := a.self(); node == self {
		return a.engines(ctx), nil
	}
	c := &a.offers
	now := time.Now()
	c.mu.Lock()
	o, ok := c.of[node]
	c.mu.Unlock()
	if ok && (o.err == nil && now.Sub(o.at) < candidatesFresh || o.err != nil && now.Sub(o.at) < candidatesFailed) {
		return o.engines, o.err
	}
	engines, err := a.enginesOf(ctx, node)
	// Cache the discovery budget expiring, never a caller abandoning a turn.
	if err != nil && ctx.Err() == context.Canceled {
		return engines, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.misses++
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
	return engines, err
}
