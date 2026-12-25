package pi

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
)

// askWait bounds asking a pi without a session what it offers.
const askWait = 60 * time.Second

// efforts are pi's thinking levels for a model that reasons; some models
// take more, which pi clamps to.
var efforts = []*apppb.Effort{
	{Id: "off", Name: "Off"}, {Id: "minimal", Name: "Minimal"}, {Id: "low", Name: "Low"},
	{Id: "medium", Name: "Medium"}, {Id: "high", Name: "High"},
}

// Models lists the models pi can use.
func (a *Agent) Models(ctx context.Context) ([]*apppb.Model, error) {
	catalog, err := a.ModelCatalog(ctx)
	if err != nil {
		return nil, err
	}
	return catalog.GetModels(), nil
}

// ModelCatalog lists Pi's models and their structured provider associations.
func (a *Agent) ModelCatalog(ctx context.Context) (*apppb.PluginModels, error) {
	base, err := a.probe(ctx, probeArgs)
	if err != nil {
		return nil, err
	}
	extensions, _ := a.extensionModels(ctx)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return a.catalog(append(base, withoutModels(extensions, base)...)), nil
}

// A truncated id could name a different model when Pi receives the selection.
func (m availableModel) selectable() bool {
	return m.ID != "" && m.Provider != "" && len(m.Provider)+1+len(m.ID) <= app.MaxOfferedModelID
}

func offeredModels(availableModels []availableModel) []availableModel {
	providers := map[string]bool{}
	// Reserve one slot per provider before filling the remaining slots in
	// Pi's order. Otherwise one large provider can exhaust the Node's list.
	for _, m := range availableModels {
		if !m.selectable() {
			continue
		}
		providers[m.Provider] = false
		if len(providers) == app.MaxOfferedModels {
			break
		}
	}
	extra := app.MaxOfferedModels - len(providers)
	var picked []availableModel
	for _, m := range availableModels {
		if len(picked) == app.MaxOfferedModels {
			break
		}
		if !m.selectable() {
			continue
		}
		if providers[m.Provider] {
			if extra == 0 {
				continue
			}
			extra--
		}
		providers[m.Provider] = true
		picked = append(picked, m)
	}
	return picked
}

func (a *Agent) catalog(availableModels []availableModel) *apppb.PluginModels {
	catalog := &apppb.PluginModels{}
	providers := map[string]*apppb.AgentOwnProvider{}
	for _, m := range offeredModels(availableModels) {
		provider := providers[m.Provider]
		a.learnWindow(m.Provider, m.ID, m.ContextWindow)
		id := m.Provider + "/" + m.ID
		model := &apppb.Model{Id: id, Name: truncate(cmp.Or(m.Name, m.ID), maxTitle), Description: truncate(m.Provider, maxTitle)}
		if m.Reasoning {
			model.Efforts = efforts
		}
		if m.Cost.Input > 0 || m.Cost.Output > 0 {
			model.Price = fmt.Sprintf("$%g/$%g per Mtok", m.Cost.Input, m.Cost.Output)
		}
		catalog.Models = append(catalog.Models, model)
		if provider == nil {
			provider = &apppb.AgentOwnProvider{Id: m.Provider, Name: m.Provider}
			providers[m.Provider] = provider
			catalog.OwnProviders = append(catalog.OwnProviders, provider)
		}
		provider.Models = append(provider.Models, id)
	}
	return catalog
}

// Commands lists what pi offers in any session: its extensions'
// commands, prompt templates and skills.
func (a *Agent) Commands(ctx context.Context) ([]*apppb.Command, error) {
	var list []*apppb.Command
	err := a.ask(ctx, askArgs, func(ctx context.Context, p *process) error {
		var err error
		list, err = commands(ctx, p)
		return err
	})
	return list, err
}

// ask runs a pi without a session in the user's home, started with args,
// for f.
func (a *Agent) ask(ctx context.Context, args []string, f func(context.Context, *process) error) error {
	ctx, cancel := context.WithTimeout(ctx, askWait)
	defer cancel()
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	return a.oneShot(ctx, home, args, func(p *process) error { return f(ctx, p) })
}
