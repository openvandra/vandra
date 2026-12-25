package app

import (
	"context"
	"strings"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/uri"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	enginesQuery = "bridge.engines"
	openQuery    = "bridge.open"
)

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
	if strings.HasPrefix(m.GetNode(), "exit:") {
		if a.exitOff.Load() {
			return "", exitUnavailable()
		}
		var id string
		err := a.update(ctx, func(tx state.Tx) error {
			e, err := loadExit(tx, strings.TrimPrefix(m.Node, "exit:"))
			if err != nil {
				return err
			}
			if e.Removed {
				return forbidden()
			}
			for _, p := range e.Providers {
				if p.Agent == m.Engine && p.Provider == m.EngineProvider {
					id = p.Id
					return nil
				}
			}
			return forbidden()
		})
		return id, err
	}
	node, ok := parseNodeID(m.GetNode())
	if !ok || !validAgentID(m.GetEngine()) || m.GetEngineProvider() != "" && !validID(m.GetEngineProvider()) {
		return "", invalid("a bridge needs a Node, an agent and, if any, a provider id")
	}
	name, known := a.networkNodeName(node)
	if !known {
		return "", invalid("no Node " + m.GetNode() + " in this Network")
	}
	listing, err := a.enginesOf(ctx, node)
	if err != nil {
		return "", err
	}
	if proto.Size(listing) > maxExitListing {
		return "", invalid("bridge listing is too large")
	}
	if err := a.update(ctx, func(tx state.Tx) error {
		return putMessage(tx, bridgeOffers, node.String(), listing)
	}); err != nil {
		return "", err
	}
	if _, self := a.self(); node != self {
		a.offers.remember(node, cachedOffer{at: time.Now(), engines: listing})
	}
	a.bridging.Lock()
	defer a.bridging.Unlock()
	id := ""
	err = a.eachEntity(ctx, providers, func(b []byte) {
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
	if err := a.update(ctx, func(tx state.Tx) error { return a.saveProvider(tx, save) }); err != nil {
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
