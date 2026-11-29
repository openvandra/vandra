package codex

import (
	"cmp"
	"context"
	"slices"

	"github.com/Bowl42/vandra/internal/app"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

// maxModelPages bounds the pages of model/list read.
const maxModelPages = 4

type nativeModel struct {
	Model       string `json:"model"`
	DisplayName string `json:"displayName"`
	Description string `json:"description"`
	Efforts     []struct {
		Effort      string `json:"reasoningEffort"`
		Description string `json:"description"`
	} `json:"supportedReasoningEfforts"`
	DefaultEffort string `json:"defaultReasoningEffort"`
	IsDefault     bool   `json:"isDefault"`
}

// configured is the model and effort Codex's settings choose for a
// directory, if they choose one.
type configured struct {
	Model    string `json:"model"`
	Effort   string `json:"model_reasoning_effort"`
	Provider string `json:"model_provider"`
}

func (a *Agent) listModels(ctx context.Context, r *rpc) ([]nativeModel, error) {
	var all []nativeModel
	cursor := ""
	for range maxModelPages {
		params := map[string]any{"limit": 50, "includeHidden": false}
		if cursor != "" {
			params["cursor"] = cursor
		}
		var page struct {
			Data       []nativeModel `json:"data"`
			NextCursor string        `json:"nextCursor"`
		}
		if err := r.call(ctx, "model/list", params, &page); err != nil {
			return nil, err
		}
		all = append(all, page.Data...)
		if cursor = page.NextCursor; cursor == "" {
			break
		}
	}
	return all, nil
}

func readConfig(ctx context.Context, r *rpc, cwd string) (configured, error) {
	params := map[string]any{"includeLayers": false}
	if cwd != "" {
		params["cwd"] = cwd
	}
	var got struct {
		Config configured `json:"config"`
	}
	err := r.call(ctx, "config/read", params, &got)
	return got.Config, err
}

// Models lists Codex's models, after one standing for what its settings
// choose.
func (a *Agent) Models(ctx context.Context) ([]*apppb.Model, error) {
	r, err := a.connect(ctx)
	if err != nil {
		return nil, err
	}
	list, err := a.listModels(ctx, r)
	if err != nil {
		return nil, err
	}
	cfg, err := readConfig(ctx, r, "")
	if err != nil {
		return nil, err
	}
	a.mu.Lock()
	a.models = list
	a.mu.Unlock()
	name := cfg.Model
	def := modelNamed(list, cfg.Model)
	if def != nil {
		name = def.DisplayName
	}
	out := []*apppb.Model{{Id: "", Name: "Default", Description: name, StandsFor: name}}
	if def != nil {
		out[0].Efforts, out[0].DefaultEffort = efforts(def), cmp.Or(cfg.Effort, def.DefaultEffort)
	}
	for _, m := range list {
		out = append(out, &apppb.Model{Id: m.Model, Name: m.DisplayName, Description: m.Description, Efforts: efforts(&m), DefaultEffort: m.DefaultEffort})
	}
	return out, nil
}

// modelNamed finds name in list, or for an empty name the default.
func modelNamed(list []nativeModel, name string) *nativeModel {
	i := slices.IndexFunc(list, func(m nativeModel) bool { return m.Model == name || name == "" && m.IsDefault })
	if i < 0 {
		return nil
	}
	return &list[i]
}

func efforts(m *nativeModel) []*apppb.Effort {
	var out []*apppb.Effort
	for _, e := range m.Efforts {
		out = append(out, &apppb.Effort{Id: e.Effort, Name: effortName(e.Effort), Description: e.Description})
	}
	return out
}

var effortNames = map[string]string{"minimal": "Minimal", "low": "Low", "medium": "Medium", "high": "High", "xhigh": "Extra high", "max": "Max", "ultra": "Ultra"}

func effortName(id string) string { return cmp.Or(effortNames[id], id) }

// turnSettings is the model and effort s's turn is to use, named
// explicitly: Codex keeps a turn's choice for the turns after it, so the
// default must be asked for by name too. Empty leaves one to Codex. A
// model model/list does not know, with no effort in the settings, has no
// effort to name: such a thread keeps the last effort chosen for it, since
// neither null nor "none" means "unset" to Codex.
func (a *Agent) turnSettings(ctx context.Context, r *rpc, s app.SessionRef) (model, effort string) {
	a.mu.Lock()
	list := a.models
	a.mu.Unlock()
	model, effort = s.Model, s.Effort
	if model == "" {
		// Unreadable settings leave the choice to Codex.
		cfg, _ := readConfig(ctx, r, s.Cwd)
		model = cfg.Model
		if effort == "" {
			effort = cfg.Effort
		}
		if model == "" {
			if m := modelNamed(list, ""); m != nil {
				model = m.Model
			}
		}
	}
	if effort == "" {
		if m := modelNamed(list, model); m != nil {
			effort = m.DefaultEffort
		}
	}
	return model, effort
}
