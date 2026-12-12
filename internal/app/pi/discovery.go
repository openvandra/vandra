package pi

import (
	"context"
	"strings"
)

type discovery struct {
	done chan struct{}
	err  error
}

// DiscoverModels runs only when someone asks for models. Loading Pi's
// extensions can start slow MCP servers. Neither the regular model probe
// nor the account probe should wait for them.
func (a *Agent) DiscoverModels(ctx context.Context) error {
	a.mu.Lock()
	if d := a.discovering; d != nil {
		a.mu.Unlock()
		select {
		case <-d.done:
			return d.err
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	d := &discovery{done: make(chan struct{})}
	a.discovering = d
	a.mu.Unlock()

	ctx, cancel := context.WithTimeout(ctx, askWait)
	defer cancel()
	models, err := a.discover(ctx)
	a.mu.Lock()
	if err == nil {
		a.extensions = models
	}
	a.discovering = nil
	d.err = err
	close(d.done)
	a.mu.Unlock()
	return err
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

func (a *Agent) extensionModels() []availableModel {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.extensions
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
