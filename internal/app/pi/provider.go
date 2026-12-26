package pi

import (
	"cmp"
	"context"
	"slices"
	"strings"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/internal/prices"
	"github.com/openvandra/vandra/internal/apppb"
)

// providerPrefix starts the ids of the providers Vandra gives a turn,
// which pi's own configuration does not have.
const providerPrefix = "vandra-"

// piAPIs are pi's names of the dialects it can reach an endpoint through,
// the one it prefers first: the Responses API where an endpoint serves
// several, Chat Completions only where it serves no other.
var piAPIs = []struct{ dialect, api string }{
	{"openai.responses", "openai-responses"},
	{"anthropic.messages", "anthropic-messages"},
	{"openai.chat_completions", "openai-completions"},
}

// ProviderDialects lists the dialects of piAPIs.
func (*Agent) ProviderDialects() []string {
	out := make([]string, len(piAPIs))
	for i, a := range piAPIs {
		out[i] = a.dialect
	}
	return out
}

// ClaudeAccount: pi does not run on one.
func (*Agent) ClaudeAccount() bool { return false }

// turnProvider is the provider the extension registers for a turn. pi
// reads the key from its file, so that it is in neither arguments nor
// environment.
type turnProvider struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	API     string   `json:"api"`
	BaseURL string   `json:"baseUrl"`
	KeyFile string   `json:"keyFile"`
	Models  []string `json:"models"`
	// ContextWindow is the models' window where the Node knows it.
	ContextWindow int64            `json:"contextWindow,omitempty"`
	ModelWindows  map[string]int64 `json:"modelWindows,omitempty"`
}

// providerFor is p as the extension registers it, and the model for pi
// to run: model, which may be one of pi's own picked for p, as p's.
// Without a model the extension has pi run p's first, listed or, where
// none is, offered by the endpoint.
func providerFor(p *app.Provider, model string) (*turnProvider, string) {
	if p == nil {
		return nil, model
	}
	api := ""
	for _, a := range piAPIs {
		if a.dialect == p.Dialect {
			api = a.api
		}
	}
	t := &turnProvider{ID: providerPrefix + p.ID, Name: p.Name, API: api, BaseURL: p.BaseURL, KeyFile: p.SecretFile, Models: slices.Clone(p.Models), ContextWindow: p.ContextWindow}
	picked := ""
	if model != "" {
		// A bridge's ids are its answering Node's, whole: a vendor before
		// the slash is part of the id, not pi's.
		if _, own, ok := strings.Cut(model, "/"); ok && !p.Bridged && !slices.Contains(t.Models, model) {
			model = own
		}
		if !slices.Contains(t.Models, model) {
			t.Models = append(t.Models, model)
		}
		picked = t.ID + "/" + model
	}
	// Give each registered model its own fallback before pi defaults to 200k.
	if t.ContextWindow == 0 {
		t.ModelWindows = make(map[string]int64)
		ids := t.Models
		if len(ids) == 0 {
			// The extension discovers these models after registration starts.
			ids = prices.DeepSeekFlashModels()
		}
		for _, id := range ids {
			if n := prices.DeepSeekFlashWindow(id); n > 0 {
				t.ModelWindows[id] = n
			}
		}
	}
	return t, picked
}

// ContextWindows also covers sessions metered before pi reported a window.
func (a *Agent) ContextWindows(_ context.Context, entries []*apppb.PluginContextWindow) ([]int64, error) {
	windows := make([]int64, len(entries))
	for i, e := range entries {
		windows[i] = a.contextWindow(e)
	}
	return windows, nil
}

func (a *Agent) contextWindow(e *apppb.PluginContextWindow) int64 {
	if n := cmp.Or(e.GetProviderWindow(), e.GetReportedWindow()); n > 0 {
		return n
	}
	model := cmp.Or(e.GetReportedModel(), e.GetModel())
	provider, id, qualified := strings.Cut(model, "/")
	if !qualified {
		id = model
		provider, _, qualified = strings.Cut(e.GetModel(), "/")
		if !qualified {
			provider = ""
		}
	}
	if e.GetProvider() != "" {
		provider = providerPrefix + e.GetProvider()
		// Custom endpoints can list IDs that themselves contain a slash.
		if id != model {
			if n := a.windowOf(provider, model); n > 0 {
				return n
			}
		}
	}
	if n := a.windowOf(provider, id); n > 0 {
		return n
	}
	return prices.DeepSeekFlashWindow(id)
}
