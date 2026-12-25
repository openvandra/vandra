package app

import (
	"slices"
	"sync"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
)

// usedProvider is a provider a session chose, with its model, and when.
type usedProvider struct {
	provider, model string
	at              int64
}

// recentProviders remembers which provider each agent's sessions chose
// last, and when each provider was last chosen by any: what stands in for
// an agent's own configuration once it cannot run. It is learned from the
// sessions when the Node starts and as they choose.
type recentProviders struct {
	mu      sync.Mutex
	byAgent map[string]usedProvider
	any     map[string]int64
}

func (r *recentProviders) note(agent, provider, model string, at int64) {
	if provider == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.byAgent == nil {
		r.byAgent, r.any = map[string]usedProvider{}, map[string]int64{}
	}
	if at >= r.byAgent[agent].at {
		r.byAgent[agent] = usedProvider{provider, model, at}
	}
	r.any[provider] = max(r.any[provider], at)
}

// candidates are the providers to try for agent, the likeliest first: the
// one its sessions chose last, with its model, then those any session
// chose, the latest first.
func (r *recentProviders) candidates(agent string) []usedProvider {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []usedProvider
	if u, ok := r.byAgent[agent]; ok {
		out = append(out, u)
	}
	var rest []usedProvider
	for p, at := range r.any {
		if len(out) == 0 || p != out[0].provider {
			rest = append(rest, usedProvider{provider: p, at: at})
		}
	}
	slices.SortFunc(rest, func(a, b usedProvider) int { return int(b.at - a.at) })
	return append(out, rest...)
}

// standInFor is the provider, and its model, that runs agent's sessions in
// place of its own configuration: the first of its candidates still there
// that serves it, other than a bridge, made for another conversation.
func (a *App) standInFor(tx state.Tx, agent string) (string, string, error) {
	for _, c := range a.recent.candidates(agent) {
		p, err := loadProvider(tx, c.provider)
		if isNotFound(err) {
			continue
		}
		if err != nil {
			return "", "", err
		}
		if _, ok := a.dialectFor(agent, p); !ok || p.GetKind() == apppb.ProviderKind_PROVIDER_KIND_BRIDGE || isLocalAgentAccount(p.GetKind()) {
			continue
		}
		return c.provider, c.model, nil
	}
	return "", "", nil
}
