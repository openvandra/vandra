package app

import (
	"context"
	"maps"
	"slices"
	"strings"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"github.com/Bowl42/vandra/internal/app/internal/uri"
	"google.golang.org/protobuf/proto"
)

const (
	enginesQuery = "bridges.engines"
	openQuery    = "bridge.open"
)

// engineLister answers "bridges.engines": this Node's agents that answer
// bridges, each with its models and the providers it can answer with. The
// Network's other Nodes, which may bridge to them, may list them too.
type engineLister struct{ a *App }

func (q engineLister) Query(ctx context.Context, _ keywire.Peer, args []byte) ([]byte, error) {
	if proto.Unmarshal(args, &apppb.ListEngines{}) != nil {
		return nil, invalid("malformed query")
	}
	return proto.Marshal(q.a.engines(ctx))
}

func (a *App) engines(ctx context.Context) *apppb.Engines {
	var stored []*apppb.Provider
	_ = a.eachEntity(ctx, providers, func(b []byte) {
		p := &apppb.Provider{}
		if proto.Unmarshal(b, p) == nil {
			stored = append(stored, p)
		}
	})
	slices.SortFunc(stored, func(x, y *apppb.Provider) int {
		return strings.Compare(x.GetName()+"\x00"+x.GetId(), y.GetName()+"\x00"+y.GetId())
	})
	a.mu.Lock()
	models := maps.Clone(a.models)
	a.mu.Unlock()
	out := &apppb.Engines{}
	for _, o := range a.offeredNow() {
		if _, ok := as[Engine](o.Agent); !ok {
			continue
		}
		allowed, own := a.answersBridges(ctx, o.ID)
		if !allowed {
			continue
		}
		e := &apppb.Engine{Agent: o.ID, Name: o.Name}
		if own {
			e.Models = models[o.ID]
		}
		for _, p := range stored {
			if with, err := a.engineWith(o.ID, p); err == nil {
				listed := with.Models
				if len(listed) == 0 {
					// An account or an endpoint without its own catalog offers the
					// agent's named models, even when its own sign-in is off.
					for _, m := range models[o.ID] {
						if m.GetId() != "" {
							listed = append(listed, m.GetId())
						}
					}
				}
				e.Providers = append(e.Providers, &apppb.EngineProvider{Id: p.GetId(), Name: p.GetName(), Kind: p.GetKind(), Models: listed})
			}
		}
		if len(e.Models) > 0 || len(e.Providers) > 0 {
			out.Engines = append(out.Engines, e)
		}
	}
	return out
}

// answersBridges says whether agent's restrictions allow bridged turns,
// and whether its own sign-in can answer them: not while it is signed out
// or its own configuration is off.
func (a *App) answersBridges(ctx context.Context, agent string) (allowed, own bool) {
	_ = a.srv.Update(ctx, func(tx state.Tx) error {
		if mayUse(tx, agent, apppb.AgentUse_AGENT_USE_BRIDGE) != nil {
			return nil
		}
		allowed = true
		off, err := ownOff(tx, agent)
		if err != nil || off {
			return err
		}
		row, err := loadAgent(tx, agent)
		own = err == nil && row.GetState() != apppb.AgentState_AGENT_STATE_SIGNED_OUT
		return nil
	})
	return allowed, own
}

// opener answers "bridge.open" with the bridge it keeps or makes.
type opener struct{ a *App }

func (q opener) Query(ctx context.Context, _ keywire.Peer, args []byte) ([]byte, error) {
	m := &apppb.OpenBridge{}
	if proto.Unmarshal(args, m) != nil {
		return nil, invalid("malformed query")
	}
	id, err := q.a.openBridge(ctx, m)
	if err != nil {
		return nil, err
	}
	return proto.Marshal(&apppb.BridgeOpened{Provider: id})
}

// bridge is the id of the bridge to m's agent on m's Node with m's
// provider: the one kept, else a new one. Whether that agent answers so is
// its Node's to say when the bridge is used.
func (a *App) openBridge(ctx context.Context, m *apppb.OpenBridge) (string, error) {
	node, ok := parseNodeID(m.GetNode())
	if !ok || !validAgentID(m.GetEngine()) || m.GetEngineProvider() != "" && !validID(m.GetEngineProvider()) {
		return "", invalid("a bridge needs a Node, an agent and, if any, a provider id")
	}
	name, known := a.networkNodeName(node)
	if !known {
		return "", invalid("no Node " + m.GetNode() + " in this Network")
	}
	a.bridging.Lock()
	defer a.bridging.Unlock()
	id := ""
	err := a.eachEntity(ctx, providers, func(b []byte) {
		p := &apppb.Provider{}
		if id == "" && proto.Unmarshal(b, p) == nil && p.GetKind() == apppb.ProviderKind_PROVIDER_KIND_BRIDGE &&
			p.GetNode() == node.String() && p.GetEngine() == m.GetEngine() && p.GetEngineProvider() == m.GetEngineProvider() {
			id = p.GetId()
		}
	})
	if err != nil || id != "" {
		return id, err
	}
	if m.GetName() != "" {
		name = m.GetName()
	} else {
		name += " · " + m.GetEngine()
	}
	// Only a label, of names that may each be long: cut, not refused.
	name = truncate(name, maxProviderName)
	id = uri.NewID().String()
	save := &apppb.SaveProvider{Id: id, Name: name, Kind: apppb.ProviderKind_PROVIDER_KIND_BRIDGE,
		Node: node.String(), Engine: m.GetEngine(), EngineProvider: m.GetEngineProvider()}
	if err := a.srv.Update(ctx, func(tx state.Tx) error { return a.saveProvider(tx, save) }); err != nil {
		return "", err
	}
	return id, nil
}

// networkNodeName names node if it is this Node or another of its Network.
func (a *App) networkNodeName(node keywire.NodeID) (string, bool) {
	if a.Nodes == nil {
		return "", false
	}
	if _, self := a.Nodes.Self(); self == node {
		return "This Node", true
	}
	for _, o := range a.Nodes.Others() {
		if o.ID == node {
			return o.Name, true
		}
	}
	return "", false
}
