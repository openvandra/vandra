package claude

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/Bowl42/vandra/internal/app"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

// nativeModel is a model as Claude Code lists it. Its "default" row is
// whatever the user's configuration chooses.
type nativeModel struct {
	Value         string   `json:"value"`
	ResolvedModel string   `json:"resolvedModel"`
	DisplayName   string   `json:"displayName"`
	Description   string   `json:"description"`
	Efforts       []string `json:"supportedEffortLevels"`
}

var effortNames = map[string]string{"low": "Low", "medium": "Medium", "high": "High", "xhigh": "Extra high", "max": "Max"}

// Models lists models from a probe started in an empty directory with no prompt.
func (a *Agent) Models(ctx context.Context) ([]*apppb.Model, error) {
	r, err := a.probe(ctx)
	if err != nil {
		return nil, err
	}
	return r.models, nil
}

// Resolve names the model a listed id resolved to, as "claude-opus-5-5"
// for "opus".
func (a *Agent) Resolve(id string) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.resolved[id]
}

func (a *Agent) models(ctx context.Context, p *process) ([]*apppb.Model, error) {
	var init struct {
		Models []nativeModel `json:"models"`
	}
	if err := json.Unmarshal(p.init, &init); err != nil {
		return nil, fmt.Errorf("claude: models: %w", err)
	}
	out := make([]*apppb.Model, 0, len(init.Models))
	resolved := map[string]string{}
	for _, m := range init.Models {
		id := m.Value
		if id == "default" {
			id = ""
		}
		name, about, price := described(m.DisplayName, m.Description)
		model := &apppb.Model{Id: id, Name: name, Description: about, Price: price}
		for _, e := range m.Efforts {
			model.Efforts = append(model.Efforts, &apppb.Effort{Id: e, Name: cmp.Or(effortNames[e], e)})
		}
		out = append(out, model)
		resolved[id] = m.ResolvedModel
	}
	// The default stands for the model it resolves to, by that one's name.
	for _, m := range out {
		if m.GetId() != "" || resolved[""] == "" {
			continue
		}
		m.StandsFor = resolved[""]
		for _, o := range out {
			if o.GetId() != "" && resolved[o.GetId()] == resolved[""] {
				m.StandsFor = o.GetName()
			}
		}
	}
	// Each model's effort unless one is chosen is what Claude Code applies
	// to it: the user's configuration, else the model's own. The default
	// is asked for first, before another model is set.
	for _, m := range out {
		if len(m.GetEfforts()) == 0 {
			continue
		}
		if m.GetId() != "" {
			if _, err := p.control(ctx, map[string]any{"subtype": "set_model", "model": m.GetId()}); err != nil {
				continue
			}
		}
		if e, err := appliedEffort(ctx, p); err == nil && slices.ContainsFunc(m.GetEfforts(), func(x *apppb.Effort) bool { return x.GetId() == e }) {
			m.DefaultEffort = e
		}
	}
	a.mu.Lock()
	a.resolved = resolved
	a.mu.Unlock()
	return out, nil
}

// described reads Claude Code's description of a model, "Opus 5.5 · Best
// for everyday, complex tasks · $4/$20 per Mtok", for its full name, what
// it is for and its price: a first part that starts with the display name
// is its name, a last that starts with "$" its price. A description
// worded otherwise is kept whole.
func described(display, description string) (name, about, price string) {
	parts := strings.Split(description, " · ")
	name = display
	if display != "" && len(parts) > 1 && strings.HasPrefix(parts[0], display) {
		name, parts = parts[0], parts[1:]
	}
	if n := len(parts); n > 1 && strings.HasPrefix(parts[n-1], "$") {
		price, parts = parts[n-1], parts[:n-1]
	}
	return name, strings.Join(parts, " · "), price
}

// appliedEffort is the effort p's model runs at.
func appliedEffort(ctx context.Context, p *process) (string, error) {
	r, err := p.control(ctx, map[string]any{"subtype": "get_settings"})
	if err != nil {
		return "", err
	}
	var got struct {
		Applied struct {
			Effort string `json:"effort"`
		} `json:"applied"`
	}
	if err := json.Unmarshal(r.Response, &got); err != nil {
		return "", fmt.Errorf("claude: settings: %w", err)
	}
	return got.Applied.Effort, nil
}

// settingsArgs are the flags fixing s's model and effort, if chosen.
func settingsArgs(s app.SessionRef) []string {
	var args []string
	if s.Model != "" {
		args = append(args, "--model", s.Model)
	}
	if s.Effort != "" {
		args = append(args, "--effort", s.Effort)
	}
	return args
}

// checkSettings confirms that p uses the model and effort s chose, as
// Claude Code says it applied them.
func checkSettings(ctx context.Context, p *process, s app.SessionRef, resolved string) error {
	if s.Model == "" && s.Effort == "" {
		return nil
	}
	r, err := p.control(ctx, map[string]any{"subtype": "get_settings"})
	if err != nil {
		return err
	}
	var got struct {
		Applied struct {
			Model  string `json:"model"`
			Effort string `json:"effort"`
		} `json:"applied"`
	}
	if err := json.Unmarshal(r.Response, &got); err != nil {
		return fmt.Errorf("claude: settings: %w", err)
	}
	if s.Model != "" && got.Applied.Model != s.Model && got.Applied.Model != resolved {
		return fmt.Errorf("claude: asked for model %s, runs %s", s.Model, got.Applied.Model)
	}
	if s.Effort != "" && got.Applied.Effort != s.Effort {
		return fmt.Errorf("claude: asked for effort %s, runs %s", s.Effort, got.Applied.Effort)
	}
	return nil
}
