package app

import (
	"context"
	"slices"
	"time"

	"google.golang.org/protobuf/proto"
)

const (
	offerTimeout   = 30 * time.Second
	offerRetry     = time.Minute
	offerRetryMax  = 10 * time.Minute
	offerRefreshed = 6 * time.Hour
	// offerInstalled is how often an Installed agent's program is looked
	// at, to ask again as soon as it is upgraded.
	offerInstalled = time.Minute
)

// offerLoop asks agent for what it offers, again after a while, failing
// sooner, and once its program is upgraded; it keeps it bounded in
// kept[id], publishing the agents when it changes, until ctx ends.
func offerLoop[T proto.Message](ctx context.Context, a *App, agent Agent, fetch func(context.Context) ([]T, error), bound func([]T) []T, kept map[string][]T, id string) {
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
	for {
		select {
		case <-ctx.Done():
			return
		case <-due.C:
		case <-looks:
			if stamp() == asked {
				continue
			}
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
		a.mu.Lock()
		same := slices.EqualFunc(kept[id], list, func(x, y T) bool { return proto.Equal(x, y) })
		kept[id] = list
		a.mu.Unlock()
		if !same {
			_ = a.publishAgents(ctx)
		}
	}
}
