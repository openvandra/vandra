package app

import (
	"context"
	"slices"
	"strings"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// viaArgs is the agent of a machine of the Network a started session's
// model answers through: its own sign-in, or one of that machine's
// providers.
type viaArgs struct{ Node, Agent, Provider string }

// viaBridge is the id of the bridge through in, the one kept or a new one.
// in.Node is a Node id.
func (a *App) viaBridge(ctx context.Context, in viaArgs) (string, error) {
	node, _ := parseNodeID(in.Node)
	engines, err := a.enginesOf(ctx, node)
	if err != nil {
		return "", err
	}
	var e *apppb.Engine
	var names []string
	for _, x := range engines.GetEngines() {
		if x.GetAgent() == in.Agent || strings.EqualFold(x.GetName(), in.Agent) {
			e = x
		}
		names = append(names, x.GetAgent())
	}
	if e == nil {
		if len(names) == 0 {
			return "", invalid("no agent there answers for another")
		}
		slices.Sort(names)
		return "", invalid("no agent " + in.Agent + " there answers for another; there are " + strings.Join(names, ", "))
	}
	provider := ""
	if in.Provider != "" {
		names = names[:0]
		for _, p := range e.GetProviders() {
			if p.GetId() == in.Provider || strings.EqualFold(p.GetName(), in.Provider) {
				provider = p.GetId()
			}
			names = append(names, p.GetName())
		}
		if provider == "" {
			if len(names) == 0 {
				return "", invalid(e.GetAgent() + " there has no providers: omit via.provider")
			}
			slices.Sort(names)
			return "", invalid("no provider " + in.Provider + " for " + e.GetAgent() + " there; there are " + strings.Join(names, ", "))
		}
	}
	return a.openBridge(ctx, &apppb.OpenBridge{Node: node.String(), Engine: e.GetAgent(), EngineProvider: provider})
}

// enginesOf are the agents of node that answer for others.
func (a *App) enginesOf(ctx context.Context, node keywire.NodeID) (*apppb.Engines, error) {
	if _, self := a.self(); node == self {
		return a.engines(ctx), nil
	}
	if a.Nodes == nil {
		return nil, invalid("this Node reaches no other")
	}
	ctx, cancel := context.WithTimeout(ctx, partyTimeout)
	defer cancel()
	cl, err := a.Nodes.Client(ctx, node)
	if err != nil {
		return nil, err
	}
	args, err := proto.Marshal(&apppb.ListEngines{})
	if err != nil {
		return nil, err
	}
	b, err := cl.Query(ctx, enginesQuery, args)
	if err != nil {
		return nil, err
	}
	out := &apppb.Engines{}
	return out, proto.Unmarshal(b, out)
}
