package pi

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"time"

	"github.com/Bowl42/vandra/internal/app"
	"github.com/Bowl42/vandra/internal/apppb"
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
	var availableModels []availableModel
	err := a.ask(ctx, probeArgs, func(p *process) error {
		var err error
		availableModels, err = available(ctx, p)
		return err
	})
	if err != nil {
		return nil, err
	}
	return a.catalog(availableModels), nil
}

func (a *Agent) catalog(availableModels []availableModel) *apppb.PluginModels {
	catalog := &apppb.PluginModels{}
	providers := map[string]*apppb.AgentOwnProvider{}
	// Reserve one slot per provider before filling the remaining slots in
	// Pi's order. Otherwise one large provider can exhaust the Node's list.
	for _, m := range availableModels {
		if m.ID == "" || m.Provider == "" {
			continue
		}
		providers[m.Provider] = nil
		if len(providers) == app.MaxOfferedModels {
			break
		}
	}
	extra := app.MaxOfferedModels - len(providers)
	for _, m := range availableModels {
		if len(catalog.Models) == app.MaxOfferedModels {
			break
		}
		if m.ID == "" || m.Provider == "" {
			continue
		}
		provider := providers[m.Provider]
		if provider != nil {
			if extra == 0 {
				continue
			}
			extra--
		}
		a.learnWindow(m.Provider, m.ID, m.ContextWindow)
		id := truncate(m.Provider+"/"+m.ID, maxTitle)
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
	err := a.ask(ctx, askArgs, func(p *process) error {
		var err error
		list, err = commands(ctx, p)
		return err
	})
	return list, err
}

// ask runs a pi without a session in the user's home, started with args,
// for f.
func (a *Agent) ask(ctx context.Context, args []string, f func(*process) error) error {
	ctx, cancel := context.WithTimeout(ctx, askWait)
	defer cancel()
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	return a.oneShot(ctx, home, args, f)
}
