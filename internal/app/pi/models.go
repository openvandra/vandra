package pi

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"time"

	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

// askWait bounds asking a pi without a session what it offers.
const askWait = 60 * time.Second

// maxModels bounds the models listed.
const maxModels = 512

// efforts are pi's thinking levels for a model that reasons; some models
// take more, which pi clamps to.
var efforts = []*apppb.Effort{
	{Id: "off", Name: "Off"}, {Id: "minimal", Name: "Minimal"}, {Id: "low", Name: "Low"},
	{Id: "medium", Name: "Medium"}, {Id: "high", Name: "High"},
}

// Models lists the models pi can use, as provider/id.
func (a *Agent) Models(ctx context.Context) ([]*apppb.Model, error) {
	var list []*apppb.Model
	err := a.ask(ctx, func(p *process) error {
		models, err := available(ctx, p)
		if err != nil {
			return err
		}
		for _, m := range models {
			if m.ID == "" || m.Provider == "" || len(list) >= maxModels {
				continue
			}
			a.learnWindow(m.Provider, m.ID, m.ContextWindow)
			model := &apppb.Model{Id: truncate(m.Provider+"/"+m.ID, maxTitle), Name: truncate(cmp.Or(m.Name, m.ID), maxTitle), Description: truncate(m.Provider, maxTitle)}
			if m.Reasoning {
				model.Efforts = efforts
			}
			if m.Cost.Input > 0 || m.Cost.Output > 0 {
				model.Price = fmt.Sprintf("$%g/$%g per Mtok", m.Cost.Input, m.Cost.Output)
			}
			list = append(list, model)
		}
		return nil
	})
	return list, err
}

// Commands lists what pi offers in any session: its extensions'
// commands, prompt templates and skills.
func (a *Agent) Commands(ctx context.Context) ([]*apppb.Command, error) {
	var list []*apppb.Command
	err := a.ask(ctx, func(p *process) error {
		var err error
		list, err = commands(ctx, p)
		return err
	})
	return list, err
}

// ask runs a pi without a session in the user's home for f.
func (a *Agent) ask(ctx context.Context, f func(*process) error) error {
	ctx, cancel := context.WithTimeout(ctx, askWait)
	defer cancel()
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	return a.oneShot(ctx, home, f)
}
