package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"time"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
	"github.com/Bowl42/vandra/internal/router"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

type routedUpstream struct {
	fallbacks []*routedUpstream
	provider  *apppb.Provider
	model     string
	// router chose it; fallback says why it is not the router's choice.
	router    string
	fallback  string
	decidedUs uint64
}

func upstreamID(node, agent, provider, model string) string {
	b, _ := json.Marshal([]string{node, agent, provider, model})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
func candidateOf(p *apppb.Provider, model string) router.Candidate {
	node := p.GetNode()
	if p.GetExitId() != "" {
		node = "exit:" + p.ExitId + ":" + node
	}
	return router.Candidate{ID: upstreamID(node, p.GetEngine(), p.GetEngineProvider(), model), Node: p.GetNode(), Agent: p.GetEngine(), Provider: p.GetEngineProvider(), Model: model}
}

// Candidates are the permitted engines' advertised models and providers, plus
// stored bridges whose Nodes could not be reached. No credentials leave here.
func (a *App) routerCandidates(ctx context.Context, pick *apppb.Provider, model string, previous *apppb.TurnVia) ([]router.Candidate, map[string]*routedUpstream) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	list := []router.Candidate{}
	overflow := false
	choices := map[string]*routedUpstream{}
	if pick.GetExitId() == "" {
		list = append(list, candidateOf(pick, model))
		choices[list[0].ID] = &routedUpstream{provider: pick, model: model}
	}
	add := func(c router.Candidate, p *apppb.Provider) {
		if _, ok := choices[c.ID]; ok {
			for i := range list {
				if list[i].ID == c.ID {
					if len(c.Limits) == 0 {
						c.Limits = list[i].Limits
					}
					if len(c.Price) == 0 {
						c.Price = list[i].Price
					}
					list[i] = c
					break
				}
			}
			return
		}
		if len(list) >= router.MaxCandidates {
			overflow = true
			return
		}
		list = append(list, c)
		choices[c.ID] = &routedUpstream{provider: p, model: c.Model}
	}
	a.exitRouterCandidates(ctx, pick, model, previous, add)
	_, self := a.self()
	nodes := []NodeInfo{{ID: self}}
	if a.Nodes != nil {
		nodes = append(nodes, a.Nodes.Others()...)
	}
	status := map[string]*bool{}
	allowed := map[string]bool{}
	knownNodes := map[string]bool{}
	for _, n := range nodes {
		knownNodes[n.ID.String()] = true
	}
	observed := func(c router.Candidate) *bool {
		health := status[c.Node]
		if health == nil || !*health {
			return health
		}
		available := allowed[upstreamID(c.Node, c.Agent, c.Provider, "")]
		return &available
	}
	for _, n := range nodes {
		if ctx.Err() != nil {
			break
		}
		queryCtx, queryCancel := context.WithTimeout(ctx, 500*time.Millisecond)
		engines, err := a.cachedEnginesOf(queryCtx, n.ID)
		queryCancel()
		reachable := err == nil
		// A canceled query says nothing about the remote Node's health.
		if ctx.Err() == nil || err == nil {
			status[n.ID.String()] = &reachable
		}
		if err != nil {
			continue
		}
		for _, e := range engines.GetEngines() {
			appendModels := func(provider string, models []string, catalog []*apppb.Model) {
				allowed[upstreamID(n.ID.String(), e.GetAgent(), provider, "")] = true
				p := &apppb.Provider{Kind: apppb.ProviderKind_PROVIDER_KIND_BRIDGE, Node: n.ID.String(), Engine: e.GetAgent(), EngineProvider: provider}
				// The empty model preserves an engine's native default.
				ids := []string{""}
				ids = append(ids, models...)
				for _, id := range ids {
					c := candidateOf(p, id)
					c.Reachable = &reachable
					for _, m := range catalog {
						if m.GetId() == id && m.GetPrice() != "" {
							c.Price, _ = json.Marshal(m.GetPrice())
							break
						}
					}
					if n.ID == self {
						key := provider
						if key == "" {
							key = "home:" + e.GetAgent()
						}
						_ = a.srv.Update(ctx, func(tx state.Tx) error {
							b, ok, err := tx.Get(limits, key)
							if err == nil && ok {
								row := &apppb.ProviderLimits{}
								if proto.Unmarshal(b, row) == nil {
									c.Limits, _ = protojson.Marshal(row)
								}
							}
							return err
						})
					}
					add(c, p)
				}
			}
			if e.GetOwn() {
				ids := make([]string, 0, len(e.GetModels()))
				for _, m := range e.GetModels() {
					ids = append(ids, m.GetId())
				}
				appendModels("", ids, e.GetModels())
			}
			for _, p := range e.GetProviders() {
				models := p.GetModels()
				if len(models) == 0 {
					for _, m := range e.GetCatalog() {
						models = append(models, m.GetId())
					}
				}
				appendModels(p.GetId(), models, e.GetCatalog())
			}
		}
	}
	// Preserve a known bridge even when discovery fails; otherwise sticky cannot
	// distinguish an unavailable previous upstream from an unadvertised one.
	_ = a.eachEntity(ctx, providers, func(b []byte) {
		p := &apppb.Provider{}
		if proto.Unmarshal(b, p) != nil || p.GetKind() != apppb.ProviderKind_PROVIDER_KIND_BRIDGE || p.GetExitId() != "" {
			return
		}
		c := candidateOf(p, model)
		c.Reachable = observed(c)
		if _, ok := choices[c.ID]; !ok {
			add(c, p)
		}
	})
	if previous != nil && previous.GetExitId() == "" && knownNodes[previous.GetNode()] {
		p := &apppb.Provider{Kind: apppb.ProviderKind_PROVIDER_KIND_BRIDGE, Node: previous.GetNode(), Engine: previous.GetAgent(), EngineProvider: previous.GetProvider()}
		c := candidateOf(p, previous.GetModel())
		c.Reachable = observed(c)
		add(c, p)
	}
	for i := range list {
		if list[i].Reachable == nil {
			list[i].Reachable = observed(list[i])
		}
	}
	// A successful discovery is authoritative about permission. Failed discovery
	// retains known choices so offline upstreams can still participate in failover.
	permitted := list[:0]
	for _, c := range list {
		if choices[c.ID].provider.GetExitId() != "" {
			permitted = append(permitted, c)
			continue
		}
		if health := status[c.Node]; health != nil && *health && !allowed[upstreamID(c.Node, c.Agent, c.Provider, "")] {
			delete(choices, c.ID)
			continue
		}
		permitted = append(permitted, c)
	}
	list = permitted
	if overflow {
		return nil, choices
	}
	return list, choices
}

func viaCandidate(v *apppb.TurnVia) string {
	if v == nil {
		return ""
	}
	return candidateOf(&apppb.Provider{Node: v.Node, Engine: v.Agent, EngineProvider: v.Provider, ExitId: v.ExitId}, v.Model).ID
}
