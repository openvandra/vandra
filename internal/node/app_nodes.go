package node

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app"
)

const nodeConnectTimeout = 10 * time.Second

type appNodes struct {
	id     keywire.NetworkID
	roster *keywire.Roster
	key    keywire.Key
	net    *keywire.Network
	// version counts the roster's changes.
	version atomic.Uint64

	mu sync.Mutex
	// Each owner Node holds at most one client, kept by its static key. A
	// client opens every request on the best connection of the moment, so it
	// outlives any one connection; the roster's keys do not change.
	clients map[keywire.Key]*state.Client
}

var _ app.Nodes = (*appNodes)(nil)

// newAppNodes watches id's roster until stop is called.
func newAppNodes(id identity, net *keywire.Network) (nodes *appNodes, stop func(), err error) {
	n := &appNodes{
		id: id.Network, roster: id.Roster, key: id.Keypair.Public,
		net:     net,
		clients: make(map[keywire.Key]*state.Client),
	}
	// The roster calls this before the change that caused it returns.
	stop, err = n.roster.Watch(func() { n.version.Add(1) })
	if err != nil {
		return nil, nil, err
	}
	return n, stop, nil
}

func (n *appNodes) RosterVersion() uint64 { return n.version.Load() }

func (n *appNodes) Self() (keywire.NetworkID, keywire.NodeID) {
	node, _ := n.roster.NodeOf(n.key)
	return n.id, node
}

func (n *appNodes) SelfName() string {
	for _, owner := range n.roster.Owners() {
		if owner.NoiseKey == n.key {
			return owner.Name
		}
	}
	return ""
}

func (n *appNodes) Others() []app.NodeInfo {
	var others []app.NodeInfo
	for _, owner := range n.roster.Owners() {
		if owner.NoiseKey != n.key && !owner.Conflict {
			online := n.net != nil && n.net.Connected(owner.NoiseKey)
			others = append(others, app.NodeInfo{ID: owner.Node, Name: owner.Name, Online: online})
		}
	}
	return others
}

func (n *appNodes) Alone() bool {
	owners := n.roster.Owners()
	return len(owners) == 1 && owners[0].NoiseKey == n.key && !owners[0].Conflict && owners[0].Node != (keywire.NodeID{})
}

// nodeKey finds the static key of the owner Node node names, if admitted.
func (n *appNodes) nodeKey(node keywire.NodeID) (keywire.Key, bool) {
	for _, owner := range n.roster.Owners() {
		if owner.Node == node && !owner.Conflict {
			return owner.NoiseKey, true
		}
	}
	return keywire.Key{}, false
}

func (n *appNodes) Client(_ context.Context, node keywire.NodeID) (*state.Client, error) {
	key, ok := n.nodeKey(node)
	if !ok {
		return nil, errors.New("node: no such owner Node in the roster")
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.net == nil {
		return nil, errors.New("node: network not ready")
	}
	cl := n.clients[key]
	if cl == nil {
		var err error
		cl, err = state.NewClient(state.ForPeer(n.net, key), state.ClientOptions{RequestTimeout: nodeConnectTimeout, Limits: app.Limits()})
		if err != nil {
			return nil, err
		}
		n.clients[key] = cl
	}
	return cl, nil
}

func (n *appNodes) pruneClients() {
	alive := make(map[keywire.Key]struct{})
	for _, owner := range n.roster.Owners() {
		if !owner.Conflict {
			alive[owner.NoiseKey] = struct{}{}
		}
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	for k := range n.clients {
		if _, ok := alive[k]; !ok {
			delete(n.clients, k)
		}
	}
}
