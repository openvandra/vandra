package acpagent

import (
	"context"
	"encoding/json"
	"os"
	"sync"

	"github.com/Bowl42/vandra/internal/app/acp"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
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
	ID   string `json:"id"`
	Name string `json:"name"`
}

// NewKeptModels loads any models and thinking levels last saved at path.
func NewKeptModels(path, modelOption, effortOption string) *KeptModels {
	k := &KeptModels{path: path, model: modelOption, effort: effortOption}
	if b, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(b, &k.kept)
	}
	return k
}

// Keep updates the remembered models and thinking levels from s and saves
// them to disk.
func (k *KeptModels) Keep(s acp.SessionSetup) {
	k.mu.Lock()
	defer k.mu.Unlock()
	for _, o := range s.ConfigOptions {
		switch {
		case k.model != "" && (o.Category == k.model || o.ID == k.model):
			k.kept.Models = k.kept.Models[:0]
			for _, v := range o.Options {
				k.kept.Models = append(k.kept.Models, &keptModel{ID: v.Value, Name: v.Name})
			}
		case k.effort != "" && (o.Category == k.effort || o.ID == k.effort):
			k.kept.Effort = o.Options
		}
	}
	if b, err := json.Marshal(k.kept); err == nil {
		_ = os.WriteFile(k.path, b, 0o600)
	}
}

// Models are the agent's own default and the models its sessions last
// offered, each with the thinking levels they offered.
func (k *KeptModels) Models(context.Context) ([]*apppb.Model, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	var efforts []*apppb.Effort
	for _, e := range k.kept.Effort {
		if e.Value != "" {
			efforts = append(efforts, &apppb.Effort{Id: e.Value, Name: e.Name, Description: e.Description})
		}
	}
	out := []*apppb.Model{{Name: "Default", Efforts: efforts}}
	for _, m := range k.kept.Models {
		out = append(out, &apppb.Model{Id: m.ID, Name: m.Name, Efforts: efforts})
	}
	return out, nil
}
