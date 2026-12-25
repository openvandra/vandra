package claude

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
)

// nativeModel is a model as Claude Code lists it: value is how its picker
// names it, often an alias as "opus", and resolvedModel the model that
// runs now, as "claude-opus-5-5". Its "default" row is whatever the user's
// configuration chooses.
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

// models lists each model as Claude Code's own picker names it, often by
// an alias as "opus" that means its latest Opus, with the one model each
// resolves to now. The default, empty, names none and leaves the choice to
// the user's own configuration. Rows that run no one model are left out.
func (a *Agent) models(ctx context.Context, p *process) ([]*apppb.Model, error) {
	var init struct {
		Models []nativeModel `json:"models"`
	}
	if err := json.Unmarshal(p.init, &init); err != nil {
		return nil, fmt.Errorf("claude: models: %w", err)
	}
	out := make([]*apppb.Model, 0, len(init.Models))
	var own *apppb.Model
	for _, m := range init.Models {
		id := m.Value
		if id == "default" {
			if own != nil {
				continue
			}
			id = ""
		} else if !oneModel(m) || slices.ContainsFunc(out, func(o *apppb.Model) bool { return o.GetId() == id }) {
			continue
		}
		name, about, price := described(m.DisplayName, m.Description)
		model := &apppb.Model{Id: id, Name: name, Description: about, Price: price}
		if m.ResolvedModel != id {
			model.Resolved = m.ResolvedModel
		}
		for _, e := range m.Efforts {
			model.Efforts = append(model.Efforts, &apppb.Effort{Id: e, Name: cmp.Or(effortNames[e], e)})
		}
		if id == "" {
			own = model
		}
		out = append(out, model)
	}
	// The default stands for the model it resolves to, by that one's name.
	if own != nil && own.GetResolved() != "" {
		own.StandsFor = own.GetResolved()
		for _, o := range out {
			if o.GetId() != "" && cmp.Or(o.GetResolved(), o.GetId()) == own.GetResolved() {
				own.StandsFor = o.GetName()
				break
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
	return out, nil
}

// oneModel says whether row m runs exactly one model, the one it names
// as resolved: Claude Code's rows that switch models, "opusplan" (Opus to
// plan, Sonnet otherwise) or its lead-and-worker mix ("__MIX_ROW__"), and
// one that does not say what it resolves to, have no single id to list.
func oneModel(m nativeModel) bool {
	switch {
	case m.ResolvedModel == "", strings.HasPrefix(m.Value, "__"):
		return false
	case strings.HasPrefix(strings.ToLower(m.Value), "opusplan"):
		return false
	}
	return true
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

// switchSettings asks p, running, to answer with s's model and effort
// from its next turn, as its picker and /effort would, and confirms it
// does. An effort left to the model is its default.
func switchSettings(ctx context.Context, p *process, s app.SessionRef) error {
	p.mu.Lock()
	model, effort := p.model, p.effort
	p.mu.Unlock()
	if model != s.Model {
		req := map[string]any{"subtype": "set_model"}
		if s.Model != "" {
			req["model"] = s.Model
		}
		if _, err := p.control(ctx, req); err != nil {
			return err
		}
		// Switched, whatever comes of the effort: what it runs is known.
		p.mu.Lock()
		p.model = s.Model
		p.mu.Unlock()
		p.keep()
	}
	// A model switched to runs at its own default effort.
	if effort != s.Effort || model != s.Model && s.Effort != "" {
		var level any
		if s.Effort != "" {
			level = s.Effort
		}
		if _, err := p.control(ctx, map[string]any{"subtype": "apply_flag_settings", "settings": map[string]any{"effortLevel": level}}); err != nil {
			return err
		}
	}
	if err := checkSettings(ctx, p, s); err != nil {
		return err
	}
	p.mu.Lock()
	p.effort = s.Effort
	p.mu.Unlock()
	p.keep()
	return nil
}

// checkSettings confirms that p uses the model and effort s chose, as
// Claude Code says it applied them. A model chosen by one of Claude Code's
// aliases runs as the model p's own list says the alias resolves to.
func checkSettings(ctx context.Context, p *process, s app.SessionRef) error {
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
	if s.Model != "" && got.Applied.Model != s.Model && got.Applied.Model != resolvedBy(p, s.Model) {
		return fmt.Errorf("claude: asked for model %s, runs %s", s.Model, got.Applied.Model)
	}
	if s.Effort != "" && got.Applied.Effort != s.Effort {
		return fmt.Errorf("claude: asked for effort %s, runs %s", s.Effort, got.Applied.Effort)
	}
	return nil
}

// resolvedBy is the model p's Claude Code listed alias as resolving to,
// empty if it lists no such row.
func resolvedBy(p *process, alias string) string {
	var init struct {
		Models []nativeModel `json:"models"`
	}
	if json.Unmarshal(p.init, &init) != nil {
		return ""
	}
	for _, m := range init.Models {
		if m.Value == alias && alias != "default" {
			return m.ResolvedModel
		}
	}
	return ""
}
