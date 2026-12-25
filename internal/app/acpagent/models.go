package acpagent

import (
	"context"
	"encoding/json"
	"os"
	"sync"

	"github.com/openvandra/vandra/internal/app/acp"
	"github.com/openvandra/vandra/internal/apppb"
)

// KeptModels remembers the models and thinking levels an ACP agent's
// sessions last offered, persisted in a JSON file so Models can answer
// before a session is opened.
type KeptModels struct {
	path   string
	model  string
	effort string
	// probed says each model's levels are learned by probing it, so a
	// model not yet probed has no levels rather than the default's.
	probed  bool
	resolve func(raw string) (provider, model string)

	mu   sync.Mutex
	kept keptModels
	// def is the model the last new session of this run started on;
	// empty, not known. It is not saved, as the agent's settings may
	// choose another by the next run.
	def string
	// defEfforts remembers the default effort a clean session reported for
	// each model (and "" when no model option exists). defEffortsKnown
	// tracks probed models, including those that reported no default effort.
	defEfforts      map[string]string
	defEffortsKnown map[string]bool
}

type keptModels struct {
	// Version is the agent's version the levels were learned from, kept
	// for an agent whose models are probed.
	Version string       `json:"version,omitempty"`
	Models  []*keptModel `json:"models,omitempty"`
	// Effort are the default model's levels; nil, not yet known.
	Effort *[]acp.ConfigValue `json:"effort,omitempty"`
}

type keptModel struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Efforts are the model's own levels; nil, not yet known.
	Efforts *[]acp.ConfigValue `json:"efforts,omitempty"`
}

// NewKeptModels loads any models and thinking levels last saved at path,
// for an agent whose models share the default's levels until a session
// says their own.
func NewKeptModels(path, modelOption, effortOption string) *KeptModels {
	k := &KeptModels{path: path, model: modelOption, effort: effortOption}
	if b, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(b, &k.kept)
	}
	return k
}

// NewProbedModels is NewKeptModels for an agent that probes each model
// for its levels: one not yet probed offers none, and what was saved is
// used only if learned from the same known version of the agent, as
// another version may offer other levels.
func NewProbedModels(path, modelOption, effortOption, version string) *KeptModels {
	k := NewKeptModels(path, modelOption, effortOption)
	k.probed = true
	if version == "" || k.kept.Version != version {
		k.kept = keptModels{Version: version}
	}
	return k
}

// SetResolver configures a model id resolver used to populate Model.Resolved
// for family grouping and catalog price lookup.
func (k *KeptModels) SetResolver(fn func(raw string) (provider, model string)) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.resolve = fn
}

// Keep updates the remembered models and thinking levels from a session
// opened, its levels the default's only if it is new, and saves them.
func (k *KeptModels) Keep(s acp.SessionSetup, fresh bool) {
	k.keep(s.ConfigOptions, fresh)
}

// KeepConfig updates the remembered thinking levels for the model active
// in opts, without changing the default model's own levels, and saves
// them to disk.
func (k *KeptModels) KeepConfig(opts []acp.ConfigOption) {
	k.keep(opts, false)
}

func (k *KeptModels) keep(opts []acp.ConfigOption, setDefault bool) {
	k.mu.Lock()
	defer k.mu.Unlock()
	var modelOpt *acp.ConfigOption
	var effortOpt *acp.ConfigOption
	for i := range opts {
		o := &opts[i]
		switch {
		case k.model != "" && (o.Category == k.model || o.ID == k.model):
			modelOpt = o
		case k.effort != "" && (o.Category == k.effort || o.ID == k.effort):
			effortOpt = o
		}
	}
	// A new session says the default's model and levels together, even
	// in saying none: neither is kept from a session before.
	if modelOpt == nil && effortOpt == nil && !setDefault {
		return
	}
	// A session offering no levels says its model has none.
	efforts := []acp.ConfigValue{}
	if effortOpt != nil {
		efforts = append(efforts, effortOpt.Options...)
	}
	if setDefault {
		k.def = ""
		if modelOpt != nil {
			k.def = modelOpt.Current()
		}
	}
	if setDefault && k.effort != "" {
		cp := append([]acp.ConfigValue{}, efforts...)
		k.kept.Effort = &cp
		if effortOpt == nil {
			// A fresh session offering no effort option invalidates any
			// earlier default effort cache from this run.
			k.defEfforts = map[string]string{}
			k.defEffortsKnown = map[string]bool{k.def: true, "": true}
		} else {
			if k.defEfforts == nil {
				k.defEfforts = map[string]string{}
			}
			if k.defEffortsKnown == nil {
				k.defEffortsKnown = map[string]bool{}
			}
			cur := effortOpt.Current()
			k.defEfforts[k.def] = cur
			k.defEfforts[""] = cur
			k.defEffortsKnown[k.def] = true
			k.defEffortsKnown[""] = true
		}
	}
	if modelOpt != nil {
		prev := make(map[string]*[]acp.ConfigValue, len(k.kept.Models))
		for _, m := range k.kept.Models {
			prev[m.ID] = m.Efforts
		}
		cur := modelOpt.Current()
		k.kept.Models = k.kept.Models[:0]
		for _, v := range modelOpt.Options {
			if v.Value == "" {
				continue
			}
			m := &keptModel{ID: v.Value, Name: v.Name, Efforts: prev[v.Value]}
			if v.Value == cur && k.effort != "" {
				cp := append([]acp.ConfigValue{}, efforts...)
				m.Efforts = &cp
			}
			k.kept.Models = append(k.kept.Models, m)
		}
	}
	if b, err := json.Marshal(k.kept); err == nil {
		_ = os.WriteFile(k.path, b, 0o600)
	}
}

// DefaultModel is the model a new session starts on, as the last one of
// this run said; empty if none has.
func (k *KeptModels) DefaultModel() string {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.def
}

// DefaultEffort returns the default effort observed for model on a clean
// session, and whether model has been observed (empty with known=true is a
// negative cache entry).
func (k *KeptModels) DefaultEffort(model string) (string, bool) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if !k.defEffortsKnown[model] {
		return "", false
	}
	return k.defEfforts[model], true
}

// KeepDefaultEffort caches the default effort observed for model on a clean
// session, including empty for negative caching.
func (k *KeptModels) KeepDefaultEffort(model, effort string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.defEfforts == nil {
		k.defEfforts = map[string]string{}
	}
	if k.defEffortsKnown == nil {
		k.defEffortsKnown = map[string]bool{}
	}
	k.defEfforts[model] = effort
	k.defEffortsKnown[model] = true
}

// Complete says the default and every remembered model have their own
// thinking levels recorded, so discovery need not probe them again.
func (k *KeptModels) Complete() bool {
	unprobed, known := k.Unprobed()
	return known && len(unprobed) == 0
}

// Unprobed are the remembered models whose own thinking levels are not
// recorded; known says the catalog and the default's levels are.
func (k *KeptModels) Unprobed() (models []string, known bool) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.effort == "" {
		return nil, len(k.kept.Models) > 0
	}
	for _, m := range k.kept.Models {
		if m.Efforts == nil {
			models = append(models, m.ID)
		}
	}
	return models, len(k.kept.Models) > 0 && k.kept.Effort != nil
}

// Models are the agent's own default and the models its sessions last
// offered, each with the thinking levels they offered. A model whose
// levels are not known offers none, so none is asked for, unless the
// agent's models share the default's.
func (k *KeptModels) Models(context.Context) ([]*apppb.Model, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	var def []*apppb.Effort
	if k.kept.Effort != nil {
		def = toEfforts(*k.kept.Effort)
	}
	out := []*apppb.Model{{Name: "Default", Efforts: def}}
	for _, m := range k.kept.Models {
		var efforts []*apppb.Effort
		switch {
		case m.Efforts != nil:
			efforts = toEfforts(*m.Efforts)
		case !k.probed:
			efforts = def
		}
		var resolved string
		if k.resolve != nil {
			if _, r := k.resolve(m.ID); r != "" && r != m.ID {
				resolved = r
			}
		}
		out = append(out, &apppb.Model{Id: m.ID, Name: m.Name, Resolved: resolved, Efforts: efforts})
	}
	return out, nil
}

func toEfforts(values []acp.ConfigValue) []*apppb.Effort {
	var out []*apppb.Effort
	for _, e := range values {
		if e.Value != "" {
			out = append(out, &apppb.Effort{Id: e.Value, Name: e.Name, Description: e.Description})
		}
	}
	return out
}
