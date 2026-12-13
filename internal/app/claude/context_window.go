package claude

import (
	"context"
	"strings"

	"github.com/Bowl42/vandra/internal/app"
	"github.com/Bowl42/vandra/internal/app/internal/prices"
	"github.com/Bowl42/vandra/internal/apppb"
)

func (a *Agent) ContextWindows(_ context.Context, entries []*apppb.PluginContextWindow) ([]int64, error) {
	out := make([]int64, len(entries))
	for i, e := range entries {
		out[i] = a.contextWindow(e)
	}
	return out, nil
}

func windowEntry(p *app.Provider, model string) *apppb.PluginContextWindow {
	e := &apppb.PluginContextWindow{Model: model}
	if p != nil {
		e.Provider = p.ID
		e.ProviderWindow = p.ContextWindow
	}
	return e
}

// The transcript usually names the resolved model without the long-context
// suffix. The result names several models, including background requests.
func (a *Agent) learnWindow(s app.SessionRef, model string, f frame) {
	if model == "" {
		return
	}
	e := windowEntry(s.Provider, s.Model)
	a.sessionWindows.Learn(e.Provider+"\x00"+e.Model, f.ModelUsage[model].ContextWindow)
}

func (a *Agent) contextWindow(e *apppb.PluginContextWindow) int64 {
	if e.ProviderWindow > 0 {
		return e.ProviderWindow
	}
	if e.ReportedWindow > 0 {
		return e.ReportedWindow
	}
	if n := a.sessionWindows.Of(e.Provider + "\x00" + e.Model); n > 0 {
		return n
	}
	picked, long := strings.CutSuffix(strings.ToLower(e.Model), "[1m]")
	reported, alsoLong := strings.CutSuffix(strings.ToLower(e.ReportedModel), "[1m]")
	if (long || alsoLong) && (modelWindow(picked) > 0 || modelWindow(reported) > 0) {
		return 1_000_000
	}
	if e.CatalogWindow > 0 {
		return e.CatalogWindow
	}
	if n := modelWindow(reported); n > 0 {
		return n
	}
	return modelWindow(picked)
}

// Bare picker aliases use the standard window when no resolved model
// is available. Versioned IDs use the catalog, including native 1M models.
func modelWindow(name string) int64 {
	switch name {
	case "":
		return 0
	case "opus", "sonnet", "haiku":
		return 200_000
	case "fable":
		return 1_000_000
	}
	if m, ok := prices.Embedded.Lookup("anthropic", name); ok {
		return m.Window
	}
	return 0
}
