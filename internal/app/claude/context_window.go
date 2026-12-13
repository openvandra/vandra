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

// The reply can name a picker alias while modelUsage uses the resolved
// ID. With multiple entries, never guess which was the main request.
func (f frame) resultWindow(p *process, model string) int64 {
	if u, ok := f.ModelUsage[model]; ok {
		return u.ContextWindow
	}
	if len(f.ModelUsage) == 1 {
		for _, u := range f.ModelUsage {
			return u.ContextWindow
		}
	}
	if len(f.ModelUsage) > 1 && p != nil {
		if id := resolvedBy(p, model); id != "" {
			return f.ModelUsage[id].ContextWindow
		}
	}
	return 0
}

const maxSessionWindows = 512

type sessionWindow struct {
	provider, model string
	tokens          int64
}

func (a *Agent) learnWindow(s app.SessionRef, t *turn, f frame) {
	if t.model == "" {
		return
	}
	n := f.resultWindow(t.p, t.model)
	if n <= 0 {
		return
	}
	var provider string
	if s.Provider != nil {
		provider = s.Provider.ID
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.sessionWindows == nil {
		a.sessionWindows = make(map[string]sessionWindow)
	}
	if _, ok := a.sessionWindows[s.ID]; !ok {
		if len(a.windowOrder) == maxSessionWindows {
			delete(a.sessionWindows, a.windowOrder[0])
			a.windowOrder = a.windowOrder[1:]
		}
		a.windowOrder = append(a.windowOrder, s.ID)
	}
	a.sessionWindows[s.ID] = sessionWindow{provider, s.Model, n}
}

func (a *Agent) contextWindow(e *apppb.PluginContextWindow) int64 {
	if e.ProviderWindow > 0 {
		return e.ProviderWindow
	}
	if e.ReportedWindow > 0 {
		return e.ReportedWindow
	}
	a.mu.Lock()
	observed := a.sessionWindows[e.SessionId]
	a.mu.Unlock()
	if observed.tokens > 0 && observed.provider == e.Provider && observed.model == e.Model {
		return observed.tokens
	}
	picked, long := strings.CutSuffix(strings.ToLower(e.Model), "[1m]")
	reported, alsoLong := strings.CutSuffix(strings.ToLower(e.ReportedModel), "[1m]")
	if long && longContextModel(picked) || alsoLong && longContextModel(reported) {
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

func longContextModel(name string) bool {
	switch name {
	case "opus", "sonnet", "haiku", "fable":
		return true
	}
	return strings.HasPrefix(name, "claude-") && modelWindow(name) > 0
}

// A bare alias follows the CLI's current selection. Only a resolved ID
// or an explicit long-context selection establishes its window.
func modelWindow(name string) int64 {
	if name == "" {
		return 0
	}
	if n := prices.DeepSeekFlashWindow(name); n > 0 {
		return n
	}
	if m, ok := prices.Embedded.Lookup("anthropic", name); ok {
		return m.Window
	}
	return 0
}
