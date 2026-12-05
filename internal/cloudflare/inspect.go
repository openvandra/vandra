package cloudflare

import (
	"context"
	"errors"
	"fmt"
	"net/url"
)

// Worker is the relay Worker as an account holds it.
type Worker struct {
	// Exists is whether the account has the script; the rest is unset if not.
	Exists bool
	// Built is the build stamp it was uploaded with, 0 for none.
	Built int64
	// Current is whether it is the Worker this build carries.
	Current bool
	// Healthy is whether it answered a health check: at workers.dev, or as
	// itself at a host of its own.
	Healthy bool
	// serves is what it was uploaded serving, as servesTag records it.
	serves string
}

// Serves tells whether the Worker serves what opts say: their page,
// origins and Networks.
func (w Worker) Serves(opts Options) bool {
	return w.serves == serving(opts.Page, opts.origins(), opts.networks())
}

// Inspect reports the Worker named script, or DefaultScript if empty, in
// account, so that a Node can tell whether to deploy it again.
func Inspect(ctx context.Context, token, account, script string) (Worker, error) {
	return newClient(token).inspect(ctx, account, script)
}

func (c *client) inspect(ctx context.Context, account, name string) (Worker, error) {
	if len(c.module) == 0 {
		return Worker{}, ErrNoBundle
	}
	if name == "" {
		name = DefaultScript
	}
	if !accountID.MatchString(account) || !scriptName.MatchString(name) {
		return Worker{}, fmt.Errorf("cloudflare: account %q or script %q is malformed", account, name)
	}
	s, ok, err := c.script(ctx, account, name)
	if err != nil || !ok {
		return Worker{}, err
	}
	w := Worker{Exists: true, Built: s.built(), Current: s.version() == version(c.module), serves: s.tag(servesTag)}
	var got struct {
		Subdomain string `json:"subdomain"`
	}
	err = c.call(ctx, "GET", "/accounts/"+account+"/workers/subdomain", "", nil, &got)
	if err != nil && !notFound(err) {
		return Worker{}, err
	}
	// It runs if it answers at workers.dev or, as itself, at a host of its
	// own: some networks block workers.dev.
	wants := map[string]string{}
	if got.Subdomain != "" {
		wants[c.healthURL(name, got.Subdomain)] = ""
	}
	hosts, err := c.hosts(ctx, account, name)
	if err != nil {
		return Worker{}, err
	}
	for _, h := range hosts {
		wants[c.hostURL(h)] = deployment(s.version(), name, s.tag(servesTag))
	}
	hctx, cancel := context.WithTimeout(ctx, c.inspectWait)
	defer cancel()
	answered := make(chan bool, len(wants))
	for u, want := range wants {
		go func() {
			d, err := c.healthy(hctx, u)
			answered <- err == nil && (want == "" || d == want)
		}()
	}
	for range wants {
		if <-answered {
			w.Healthy = true
			break
		}
	}
	return w, ctx.Err()
}

// maxHosts bounds the hosts of its own an inspection checks a Worker at.
const maxHosts = 8

// hosts returns the hosts of its own script is bound to, none where the
// token may not read them.
func (c *client) hosts(ctx context.Context, account, script string) ([]string, error) {
	var got []struct {
		Hostname string `json:"hostname"`
		Service  string `json:"service"`
	}
	q := url.Values{"service": {script}}
	err := c.call(ctx, "GET", "/accounts/"+account+"/workers/domains?"+q.Encode(), "", nil, &got)
	if errors.Is(err, ErrPermission) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var hosts []string
	for _, d := range got {
		if d.Service == script && validHost(d.Hostname) && len(hosts) < maxHosts {
			hosts = append(hosts, d.Hostname)
		}
	}
	return hosts, nil
}
