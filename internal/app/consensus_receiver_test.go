package app

import (
	"context"
	"errors"
	"testing"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/consensus"
	"github.com/openvandra/vandra/internal/app/internal/consensus/raft"
	consgroup "github.com/openvandra/vandra/internal/app/internal/group"
	"github.com/openvandra/vandra/internal/app/internal/groupnet"
	"github.com/openvandra/vandra/internal/app/internal/registrar"
	"github.com/openvandra/vandra/internal/apppb"
)

// manyNodes is a Network whose Nodes are given.
type manyNodes struct {
	self   keywire.NodeID
	others []NodeInfo
}

func (m manyNodes) Self() (keywire.NetworkID, keywire.NodeID) { return keywire.NetworkID{1}, m.self }
func (manyNodes) SelfName() string                            { return "self" }
func (m manyNodes) Others() []NodeInfo                        { return m.others }
func (m manyNodes) Alone() bool                               { return m.self != keywire.NodeID{} && len(m.others) == 0 }
func (manyNodes) RosterVersion() uint64                       { return 0 }
func (manyNodes) Client(context.Context, keywire.NodeID) (*state.Client, error) {
	return nil, errors.New("no client")
}

type emptyStore struct{}

func (emptyStore) Update(context.Context, func(registrar.Tx) error) error { return nil }
func (emptyStore) Load(context.Context) (map[string][]byte, error)        { return nil, nil }

// nodeID is a NodeID whose consensus id is id; tail tells apart Nodes
// that share one.
func nodeID(id, tail byte) keywire.NodeID {
	var n keywire.NodeID
	n[7], n[15] = id, tail
	return n
}

// A batch is taken only from an owner Node of the Network whose
// consensus id names it alone: not from a device, not from a Node whose
// id another Node shares, nor one whose id is this Node's own.
func TestConsensusBatchesOnlyFromTheNodeTheirIDNames(t *testing.T) {
	self := nodeID(1, 0)
	good, twin, shared, mine := nodeID(2, 0), nodeID(3, 0), nodeID(3, 1), nodeID(1, 1)
	a := &App{Nodes: manyNodes{self: self, others: []NodeInfo{{ID: good}, {ID: twin}, {ID: shared}, {ID: mine}}}}
	g, err := consgroup.New(context.Background(), consgroup.Config{Self: consensusID(self), Network: "n", Dir: t.TempDir(),
		Store: emptyStore{}, Clock: consgroup.SystemClock(),
		Plugin: func(h consensus.Host) consensus.Plugin { return raft.New(h, raft.LAN) }})
	if err != nil {
		t.Fatal(err)
	}
	a.group.node.Store(g)
	args := mustMarshal(&apppb.ConsensusMessages{Messages: [][]byte{{2, '{', '}'}}})
	for name, peer := range map[string]keywire.Peer{
		"a device":             {Role: keywire.RoleGuest, Node: good},
		"a Node sharing an id": {Role: keywire.RoleOwner, Node: twin},
		"a Node with our id":   {Role: keywire.RoleOwner, Node: mine},
	} {
		var r *state.Rejection
		if _, err := (consensusReceiver{a}).Query(context.Background(), peer, args); !errors.As(err, &r) || r.Code != "forbidden" {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := (consensusReceiver{a}).Query(context.Background(), keywire.Peer{Role: keywire.RoleOwner, Node: good}, args); err != nil {
		t.Fatalf("the Node its id names: %v", err)
	}
	oversized := mustMarshal(&apppb.ConsensusMessages{Messages: [][]byte{make([]byte, groupnet.MaxMessage+1)}})
	var rejection *state.Rejection
	if _, err := (consensusReceiver{a}).Query(t.Context(), keywire.Peer{Role: keywire.RoleOwner, Node: good}, oversized); !errors.As(err, &rejection) || rejection.Code != "invalid" {
		t.Fatalf("oversized message: %v", err)
	}
}
