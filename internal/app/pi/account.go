package pi

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
)

// maxProviders bounds the providers an account names.
const maxProviders = 16

// Account names the providers pi can use and how it signs in to each.
// pi's available model list includes built-in, configured and environment
// credentials. An extension's sign-in method is its own.
func (a *Agent) Account(ctx context.Context) (*apppb.AgentAccount, *apppb.AgentRestrictions, error) {
	models, err := a.probe(ctx, probeArgs)
	if err != nil {
		return nil, nil, err
	}
	var providers []string
	for _, m := range models {
		if m.Provider != "" && len(providers) < maxProviders && !slices.Contains(providers, m.Provider) {
			providers = append(providers, m.Provider)
		}
	}
	var names []string
	if len(providers) > 0 {
		names = append(names, accountLabel(providers, a.signIns()))
	}
	extensions, err := a.extensionModels(ctx)
	if err != nil {
		if len(providers) == 0 {
			return nil, nil, err
		}
		extensions = nil
	}
	for _, m := range extensions {
		if len(providers) < maxProviders && !slices.Contains(providers, m.Provider) {
			providers = append(providers, m.Provider)
			names = append(names, m.Provider+" (extension)")
		}
	}
	if len(names) == 0 {
		return nil, nil, app.ErrSignedOut
	}
	return &apppb.AgentAccount{Label: truncate(strings.Join(names, ", "), maxTitle)}, nil, nil
}

// accountLabel names each provider by how pi signs in to it.
func accountLabel(providers []string, signIns map[string]bool) string {
	names := make([]string, len(providers))
	for i, p := range providers {
		how := "API key"
		if signIns[p] {
			how = "sign-in"
		}
		names[i] = p + " (" + how + ")"
	}
	return strings.Join(names, ", ")
}

// maxAuth bounds the credentials file read.
const maxAuth = 1 << 20

// signIns are the providers pi has signed in to rather than been given
// a key for, from its credentials file. Only each entry's type is read.
func (a *Agent) signIns() map[string]bool {
	f, err := os.Open(filepath.Join(a.Home, "auth.json"))
	if err != nil {
		return nil
	}
	defer func() { _ = f.Close() }()
	var entries map[string]struct {
		Type string `json:"type"`
	}
	if json.NewDecoder(io.LimitReader(f, maxAuth)).Decode(&entries) != nil {
		return nil
	}
	in := map[string]bool{}
	for provider, e := range entries {
		if e.Type == "oauth" && len(in) < maxProviders {
			in[provider] = true
		}
	}
	return in
}

type availableModel struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	Provider      string `json:"provider"`
	Reasoning     bool   `json:"reasoning"`
	ContextWindow int64  `json:"contextWindow"`
	Cost          struct {
		Input  float64 `json:"input"`
		Output float64 `json:"output"`
	} `json:"cost"`
}

// available is what pi says it can use: the models of the providers it has
// a key or sign-in for. Asked without extensions, an extension's own
// providers stay out.
func available(ctx context.Context, p *process) ([]availableModel, error) {
	data, err := p.call(ctx, "get_available_models", nil)
	if err != nil {
		return nil, err
	}
	var r struct {
		Models []availableModel `json:"models"`
	}
	if err := json.Unmarshal(data, &r); err != nil {
		return nil, err
	}
	return r.Models, nil
}
