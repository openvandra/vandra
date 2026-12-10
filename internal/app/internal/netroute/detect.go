package netroute

import (
	"context"
	"net"
	"strings"
	"sync"
	"time"
)

const (
	// Every bounds how long a route found is kept: a proxy started or
	// stopped since is noticed at the next request after it.
	Every = time.Minute
	// DialTimeout bounds asking whether a proxy answers.
	DialTimeout = 2 * time.Second
)

// Detector finds the Route now, from its sources in order: the first
// with a proxy that answers wins, and with none, requests go directly.
// A route is kept in memory alone, never in the Node's state, as a proxy
// URL may hold the user's proxy login.
type Detector struct {
	// Getenv reads the Node's own environment.
	Getenv func(string) string
	// Login is the proxy variables the user's login shell sets; nil or
	// empty for none.
	Login func(ctx context.Context) map[string]string
	// System is the proxy the system's network settings set, if any.
	System func(ctx context.Context) (Route, bool)
	// Dial connects to a proxy to see that it answers; nil is net's.
	Dial func(ctx context.Context, network, addr string) (net.Conn, error)
	// Now is the clock; nil is time.Now.
	Now func() time.Time

	mu    sync.Mutex
	route Route
	at    time.Time
	found bool
}

// Route is the route now, found again once Every has passed. One found
// while ctx ended is not kept: a proxy that did not answer in time may
// only have been cut short.
func (d *Detector) Route(ctx context.Context) Route {
	d.mu.Lock()
	defer d.mu.Unlock()
	now := d.now()
	if d.found && now.Sub(d.at) < Every {
		return d.route
	}
	r := d.detect(ctx)
	if ctx.Err() != nil {
		return r
	}
	d.route, d.at, d.found = r, now, true
	return r
}

// Forget has the next Route find it again, as after a request through
// it failed.
func (d *Detector) Forget() {
	d.mu.Lock()
	d.found = false
	d.mu.Unlock()
}

func (d *Detector) detect(ctx context.Context) Route {
	var skipped []string
	try := func(r Route, ok bool) (Route, bool) {
		if !ok || r.Direct() {
			return Route{}, false
		}
		if d.answers(ctx, r) {
			r.Skipped = skipped
			return r, true
		}
		skipped = append(skipped, "the proxy at "+Address(first(r.HTTPS, r.All, r.HTTP))+", from "+r.From+", does not answer")
		return Route{}, false
	}
	if d.Getenv != nil {
		if r, ok := try(fromVars(d.Getenv, "the Node's environment"), true); ok {
			return r
		}
	}
	if d.Login != nil {
		vars := d.Login(ctx)
		get := func(k string) string { return vars[k] }
		if r, ok := try(fromVars(get, "the login shell"), true); ok {
			return r
		}
	}
	if d.System != nil {
		if r, ok := try(d.System(ctx)); ok {
			return r
		}
	}
	return Route{Skipped: skipped}
}

// answers says the proxies r sends requests through accept a
// connection: the one for https and, when another, the one for http.
func (d *Detector) answers(ctx context.Context, r Route) bool {
	addr := Address(first(r.HTTPS, r.All, r.HTTP))
	if addr == "" || !d.accepts(ctx, addr) {
		return false
	}
	other := Address(first(r.HTTP, r.All))
	return other == "" || other == addr || d.accepts(ctx, other)
}

// accepts says addr accepts a connection.
func (d *Detector) accepts(ctx context.Context, addr string) bool {
	dial := d.Dial
	if dial == nil {
		var dialer net.Dialer
		dial = dialer.DialContext
	}
	ctx, cancel := context.WithTimeout(ctx, DialTimeout)
	defer cancel()
	conn, err := dial(ctx, "tcp", addr)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

// fromVars is the route variables set, the upper-case name first.
func fromVars(get func(string) string, from string) Route {
	v := func(name string) string {
		if s := strings.TrimSpace(get(name)); s != "" {
			return s
		}
		return strings.TrimSpace(get(strings.ToLower(name)))
	}
	return Route{HTTPS: v("HTTPS_PROXY"), HTTP: v("HTTP_PROXY"), All: v("ALL_PROXY"), NoProxy: v("NO_PROXY"), From: from}
}

func (d *Detector) now() time.Time {
	if d.Now != nil {
		return d.Now()
	}
	return time.Now()
}
