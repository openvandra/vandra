package acpagent

import (
	"context"
	"encoding/json"
	"os"
	"sync"

	"github.com/Bowl42/vandra/internal/app/acp"
	"github.com/Bowl42/vandra/internal/apppb"
)

// KeptModels remembers the models and thinking levels an ACP agent's
// sessions last offered, persisted in a JSON file so Models can answer
// before a session is opened.
type KeptModels struct {
	path   string
	model  string
	effort string

	mu   sync.Mutex
	kept keptModels
}

type keptModels struct {
	Models []*keptModel      `json:"models,omitempty"`
	Effort []acp.ConfigValue `json:"effort,omitempty"`
}

type keptModel struct {
	ID      string             `json:"id"`
	Name    string             `json:"name"`
	Efforts *[]acp.ConfigValue `json:"efforts,omitempty"`
}

// NewKeptModels loads any models and thinking levels last saved at path.
func NewKeptModels(path, modelOption, effortOption string) *KeptModels {
	k := &KeptModels{path: path, model: modelOption, effort: effortOption}
	if b, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(b, &k.kept)
	}
	return k
}

// Keep updates the remembered models and thinking levels from a new or
// resumed session and saves them to disk.
func (k *KeptModels) Keep(s acp.SessionSetup) {
	k.keep(s.ConfigOptions, true)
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
	if modelOpt == nil && effortOpt == nil {
		return
	}
	efforts := []acp.ConfigValue{}
	if effortOpt != nil {
		efforts = append(efforts, effortOpt.Options...)
	}
	if setDefault && effortOpt != nil {
		k.kept.Effort = efforts
	}
	if modelOpt != nil {
		prev := make(map[string]*[]acp.ConfigValue, len(k.kept.Models))
		for _, m := range k.kept.Models {
			prev[m.ID] = m.Efforts
		}
		cur := modelOpt.Current()
		k.kept.Models = k.kept.Models[:0]
		for _, v := range modelOpt.Options {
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

// Complete says every remembered model has its own thinking levels
// recorded, so discovery need not probe them again.
func (k *KeptModels) Complete() bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	if len(k.kept.Models) == 0 {
		return false
	}
	if k.effort == "" {
		return true
	}
	for _, m := range k.kept.Models {
		if m.Efforts == nil {
			return false
		}
	}
	return true
}

// Models are the agent's own default and the models its sessions last
// offered, each with the thinking levels they offered.
func (k *KeptModels) Models(context.Context) ([]*apppb.Model, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	def := toEfforts(k.kept.Effort)
	out := []*apppb.Model{{Name: "Default", Efforts: def}}
	for _, m := range k.kept.Models {
		efforts := def
		if m.Efforts != nil {
			efforts = toEfforts(*m.Efforts)
		}
		out = append(out, &apppb.Model{Id: m.ID, Name: m.Name, Efforts: efforts})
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
