package app

import (
	"context"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	// workersDevRecheck is how often a Node looks again at whether its
	// resolver misdirects workers.dev, while a relay there is down.
	workersDevRecheck = 10 * time.Minute
	workersDevTimeout = 5 * time.Second
)

// workersDevCheck is the last look at whether this Node's resolver
// misdirects workers.dev. One look runs at a time, in the background.
type workersDevCheck struct {
	mu          sync.Mutex
	checked     time.Time
	running     bool
	misdirected bool
}

// workersDevMisdirected tells whether a relay of info's on workers.dev is
// down where this Node's resolver misdirects workers.dev, as last seen;
// looking again if that was a while ago.
func (a *App) workersDevMisdirected(info RelaysInfo) bool {
	if a.Cloudflare == nil || !workersDevDown(info) {
		return false
	}
	c := &a.workersDev
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.running && time.Since(c.checked) >= workersDevRecheck {
		c.running = true
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), workersDevTimeout)
			defer cancel()
			yes := a.Cloudflare.WorkersDevMisdirected(ctx)
			c.mu.Lock()
			defer c.mu.Unlock()
			c.misdirected, c.checked, c.running = yes, time.Now(), false
		}()
	}
	return c.misdirected
}

// workersDevDown tells whether a relay of info's on workers.dev is down.
func workersDevDown(info RelaysInfo) bool {
	for _, s := range info.States {
		if u, err := url.Parse(s.URL); err == nil && !s.Connected && strings.HasSuffix(u.Hostname(), ".workers.dev") {
			return true
		}
	}
	return false
}
