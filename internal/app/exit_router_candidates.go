package app

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"time"

	"github.com/Bowl42/vandra/internal/apppb"
	"github.com/Bowl42/vandra/internal/router"
	"google.golang.org/protobuf/proto"
)

// Exit discovery is also an admission check. Unlike a Network Node, an Exit
// whose grant cannot be checked must not remain an executable fallback.
func (a *App) exitRouterCandidates(ctx context.Context, pick *apppb.Provider, model string, previous *apppb.TurnVia, add func(router.Candidate, *apppb.Provider)) {
	groups := map[string][]*apppb.Provider{}
	_ = a.eachEntity(ctx, providers, func(b []byte) {
		p := &apppb.Provider{}
		if proto.Unmarshal(b, p) == nil && p.ExitId != "" && p.Kind == apppb.ProviderKind_PROVIDER_KIND_BRIDGE {
			groups[p.ExitId] = append(groups[p.ExitId], p)
		}
	})
	ids := slices.Sorted(maps.Keys(groups))
	if i := slices.Index(ids, pick.GetExitId()); i > 0 {
		ids[0], ids[i] = ids[i], ids[0]
	}
	for _, id := range ids {
		providers := groups[id]
		if ctx.Err() != nil {
			return
		}
		queryCtx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
		cl, closeConn, err := a.exitClient(queryCtx, id)
		if err != nil {
			cancel()
			continue
		}
		b, err := cl.Query(queryCtx, enginesQuery, nil)
		closeConn()
		cancel()
		engines := &apppb.Engines{}
		if err != nil || proto.Unmarshal(b, engines) != nil {
			continue
		}
		for _, p := range providers {
			for _, e := range engines.Engines {
				if e.Agent != p.Engine {
					continue
				}
				models := []string{}
				allowed, unscoped := e.Own, false
				if p.EngineProvider == "" {
					for _, m := range e.Models {
						models = append(models, m.Id)
					}
					unscoped = len(models) == 0
				} else {
					allowed = false
					for _, provider := range e.Providers {
						if provider.Id == p.EngineProvider {
							allowed = true
							models = provider.Models
							unscoped = len(models) == 0
							if unscoped {
								for _, m := range e.Catalog {
									models = append(models, m.Id)
								}
							}
							break
						}
					}
				}
				if !allowed {
					continue
				}
				ids := append([]string{""}, models...)
				if p.ExitId == pick.GetExitId() && p.Engine == pick.GetEngine() && p.EngineProvider == pick.GetEngineProvider() && (unscoped || slices.Contains(ids, model)) {
					ids = append(ids, model)
				}
				if previous.GetExitId() == p.ExitId && previous.GetAgent() == p.Engine && previous.GetProvider() == p.EngineProvider && (unscoped || slices.Contains(ids, previous.GetModel())) {
					ids = append(ids, previous.GetModel())
				}
				reachable := true
				for _, m := range ids {
					c := candidateOf(p, m)
					c.Reachable = &reachable
					for _, entry := range e.Catalog {
						if entry.Id == m && entry.Price != "" {
							c.Price, _ = json.Marshal(entry.Price)
							break
						}
					}
					add(c, p)
				}
			}
		}
	}
}
