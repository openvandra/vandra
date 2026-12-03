package cloudflare

import (
	"context"
	"fmt"
	"time"
)

// inspectHealthWait bounds the one health check an inspection makes.
const inspectHealthWait = 15 * time.Second

// Worker is the relay Worker as an account holds it.
type Worker struct {
	// Exists is whether the account has the script; the rest is unset if not.
	Exists bool
	// Built is the build stamp it was uploaded with, 0 for none.
	Built int64
	// Current is whether it is the Worker this build carries.
	Current bool
	// Healthy is whether it answered one health check.
	Healthy bool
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
	w := Worker{Exists: true, Built: s.built(), Current: s.version() == version(c.module)}
	var got struct {
		Subdomain string `json:"subdomain"`
	}
	err = c.call(ctx, "GET", "/accounts/"+account+"/workers/subdomain", "", nil, &got)
	switch {
	case notFound(err):
		return w, nil
	case err != nil:
		return Worker{}, err
	}
	hctx, cancel := context.WithTimeout(ctx, inspectHealthWait)
	defer cancel()
	if got.Subdomain != "" {
		_, err := c.healthy(hctx, c.healthURL(name, got.Subdomain))
		w.Healthy = err == nil
	}
	return w, ctx.Err()
}
