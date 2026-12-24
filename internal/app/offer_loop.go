package app

import (
	"context"
	"slices"
	"sync"
	"time"

	"google.golang.org/protobuf/proto"
)

const (
	// offerTimeout bounds a look at what an agent offers, and at how it
	// signs in: an agent's extensions can hold its start for a minute.
	offerTimeout   = 90 * time.Second
	offerRetry     = time.Minute
	offerRetryMax  = 10 * time.Minute
	offerRefreshed = 6 * time.Hour
	// offerInstalled is how often an Installed agent's program is looked
	// at, to ask again as soon as it is upgraded.
	offerInstalled = time.Minute
)

// waker has the loops waiting on it look at their agent again: a wake
// reaches every one of them, and the next wait takes a channel of its own.
type waker struct {
	mu sync.Mutex
	ch chan struct{}
}

func newWaker() *waker { return &waker{ch: make(chan struct{})} }

// wait is the channel a loop selects on until the next wake.
func (w *waker) wait() <-chan struct{} {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.ch
}

// wake has every loop waiting look again now.
func (w *waker) wake() {
	w.mu.Lock()
	defer w.mu.Unlock()
	close(w.ch)
	w.ch = make(chan struct{})
}

// offerLoop asks gen's agent for what it offers, again after a while, once
// its program is upgraded and when it is woken, failing sooner; it keeps it
// bounded through keep under the lifecycle and application locks, publishing
// the agents when it changes, until ctx ends. keep reports whether it is unchanged.
func offerLoop[T proto.Message](ctx context.Context, a *App, gen *generation, poke *waker, fetch func(context.Context) ([]T, error), bound func([]T) []T, keep func([]T) bool) {
	agent, id := gen.Agent, gen.ID
	installed, _ := as[Installed](agent)
	stamp := func() string {
		if installed == nil {
			return ""
		}
		return installed.Installed()
	}
	var looks <-chan time.Time
	if installed != nil {
		ticker := time.NewTicker(offerInstalled)
		defer ticker.Stop()
		looks = ticker.C
	}
	due := time.NewTimer(0)
	defer due.Stop()
	retry := offerRetry
	asked := ""
	woken := poke.wait()
	for {
		select {
		case <-ctx.Done():
			return
		case <-due.C:
		case <-looks:
			if stamp() == asked {
				continue
			}
		case <-woken:
			woken = poke.wait()
		}
		asked = stamp()
		c, cancel := context.WithTimeout(ctx, offerTimeout)
		list, err := fetch(c)
		cancel()
		if ctx.Err() != nil {
			// Replaced or retired meanwhile: what it said is no longer
			// the agent's.
			return
		}
		if err != nil {
			due.Reset(retry)
			retry = min(2*retry, offerRetryMax)
			continue
		}
		due.Reset(offerRefreshed)
		retry = offerRetry
		list = bound(list)
		a.gens.mu.Lock()
		if a.gens.current[id] != gen || ctx.Err() != nil {
			a.gens.mu.Unlock()
			return
		}
		a.mu.Lock()
		same := keep(list)
		a.mu.Unlock()
		a.gens.mu.Unlock()
		if !same {
			_ = a.publishAgents(ctx)
		}
	}
}

// keepOffers replaces a cached offer while the caller holds a.mu.
func keepOffers[T proto.Message](kept map[string][]T, id string, list []T) bool {
	same := slices.EqualFunc(kept[id], list, func(x, y T) bool { return proto.Equal(x, y) })
	kept[id] = list
	return same
}
