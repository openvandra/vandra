package app

import (
	"context"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
)

// Nodes is how the app reaches the other Nodes of its Network.
type Nodes interface {
	// Self names this Node's Network and the Node itself.
	Self() (keywire.NetworkID, keywire.NodeID)
	// SelfName is this Node's name in the roster.
	SelfName() string
	// Others lists the other owner Nodes the roster admits.
	Others() []NodeInfo
	// Alone reports whether the roster holds this Node, under an id of its
	// own, and no other owner. An owner in conflict, which Others leaves
	// out, is still another.
	Alone() bool
	// RosterVersion is a counter that has moved on once a change of the
	// roster is done, and never returns to an earlier value. It takes no
	// lock.
	RosterVersion() uint64
	// Client gives the application protocol to node over a live connection,
	// direct or through another Node, connecting if none is open; it fails
	// if node cannot be reached now.
	Client(ctx context.Context, node keywire.NodeID) (*state.Client, error)
}

// NodeInfo is another owner Node of the Network.
type NodeInfo struct {
	ID     keywire.NodeID
	Name   string
	Online bool
}
