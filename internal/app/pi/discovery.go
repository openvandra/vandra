package pi

import (
	"context"
	"strings"
	"time"
)

type discovery struct {
	done chan struct{}
	err  error
}

// An extension can be removed or signed out without changing Pi's files.
const extensionLifetime = 5 * time.Minute

// DiscoverModels shares a pair of bounded probes. Each caller can leave
// without cutting short a probe another picker is waiting on.
func (a *Agent) DiscoverModels(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	a.mu.Lock()
	d := a.discovering
	if d == nil {
		d = &discovery{done: make(chan struct{})}
		a.discovering = d
		go a.runDiscovery(context.WithoutCancel(ctx), d)
	}
	a.mu.Unlock()
	select {
	case <-d.done:
		return d.err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (a *Agent) runDiscovery(ctx context.Context, d *discovery) {
	models, err := a.discover(ctx)
	a.mu.Lock()
	defer a.mu.Unlock()
	if err == nil {
		a.extensions = models
		a.extensionsUntil = time.Now().Add(extensionLifetime)
	} else {
		// Keep the old list for display, never as proof of sign-in.
		a.extensionsUntil = time.Time{}
	}
	a.discovering = nil
	d.err = err
	close(d.done)
}

func (a *Agent) discover(ctx context.Context) ([]availableModel, error) {
	base, err := a.probe(ctx, probeArgs)
	if err != nil {
		return nil, err
	}
	all, err := a.probe(ctx, askArgs)
	if err != nil {
		return nil, err
	}
	// Remember only the difference. Models removed from models.json
	// must disappear on the next fast refresh.
	extra := offeredModels(withoutModels(all, base))
	for i, m := range extra {
		extra[i].Name = strings.Clone(truncate(m.Name, maxTitle))
	}
	return extra, nil
}

func (a *Agent) extensionModels(ctx context.Context) ([]availableModel, error) {
	a.mu.Lock()
	expired := len(a.extensions) > 0 && !time.Now().Before(a.extensionsUntil)
	a.mu.Unlock()
	var err error
	if expired {
		err = a.DiscoverModels(ctx)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.extensions, err
}

// A model can move from an extension into Pi's own configuration.
func withoutModels(models, base []availableModel) []availableModel {
	if len(models) == 0 {
		return nil
	}
	type key struct{ provider, id string }
	seen := make(map[key]bool, len(base))
	for _, m := range base {
		seen[key{m.Provider, m.ID}] = true
	}
	var extra []availableModel
	for _, m := range models {
		k := key{m.Provider, m.ID}
		if !seen[k] && m.selectable() {
			extra = append(extra, m)
			seen[k] = true
		}
	}
	return extra
}

func (a *Agent) probe(ctx context.Context, args []string) ([]availableModel, error) {
	var list []availableModel
	err := a.ask(ctx, args, func(ctx context.Context, p *process) error {
		var err error
		list, err = available(ctx, p)
		return err
	})
	return list, err
}
