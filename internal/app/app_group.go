package app

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"sync/atomic"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/consensus"
	"github.com/openvandra/vandra/internal/app/internal/consensus/raft"
	consgroup "github.com/openvandra/vandra/internal/app/internal/group"
	"github.com/openvandra/vandra/internal/app/internal/groupnet"
	"github.com/openvandra/vandra/internal/app/internal/plugin"
	"github.com/openvandra/vandra/internal/app/internal/registrar"
)

const (
	// consensusName is the collection of this Node's place in the group.
	consensusName      = "consensus"
	consensusRecvQuery = "consensus.recv"
	consensusBlobs     = "consensus/"
	// consensusSlots bounds the batches from other Nodes handled at once.
	consensusSlots = 16
	// statusEvery is how often, in kernel ticks, the status row is
	// brought up to date.
	statusEvery = 5
)

// appGroup is the consensus group this Node runs, once Run started it.
type appGroup struct {
	node atomic.Pointer[consgroup.Node]
}

// consensusID is a Node's id in the consensus group: the first 64 bits of
// its NodeID, which is random. Raft takes no zero id.
func consensusID(n keywire.NodeID) uint64 {
	return binary.BigEndian.Uint64(n[:8])
}

// consensusNode is the other Node of the Network whose consensus id is
// id, if exactly one is and it is not this Node's own.
func (a *App) consensusNode(id uint64) (keywire.NodeID, bool) {
	var found keywire.NodeID
	n := 0
	if _, self := a.Nodes.Self(); consensusID(self) == id {
		return found, false
	}
	for _, o := range a.Nodes.Others() {
		if consensusID(o.ID) == id {
			found, n = o.ID, n+1
		}
	}
	return found, n == 1
}

// startGroup loads this Node's consensus group before plugin startup. A Node
// that holds none for its Network waits: a group is formed only when a
// person asks. One that cannot take part, as while another Node has its id,
// goes on without a group unless it holds one's state.
func (a *App) startGroup(ctx context.Context) error {
	var network keywire.NetworkID
	var self keywire.NodeID
	if a.Consensus != "" && a.Nodes != nil {
		network, self = a.Nodes.Self()
	}
	id := consensusID(self)
	if id == 0 {
		return a.refuseGroupState(ctx)
	}
	// Another Node's request can ask for this work as Run ends: then none
	// starts, and what a request finds afterwards is a stopped group.
	background := func(f func()) { a.turns.begin(f) }
	sender := groupnet.NewSender(ctx, a.deliverConsensus, background)
	transport := groupTransport{a, sender}
	g, err := consgroup.New(ctx, consgroup.Config{
		Self: id, Network: hex.EncodeToString(network[:]), Witness: a.Witness, Dir: a.Consensus, Store: groupStore{a}, Transport: transport,
		LoadLocal: func(ctx context.Context) (map[string][]byte, error) {
			return (groupStore{a}).load(ctx, consgroup.LocalCollection)
		},
		Exchange: transport.exchange, RosterVersion: a.Nodes.RosterVersion,
		Peers: func() []uint64 {
			others := a.Nodes.Others()
			if len(others) > 255 {
				return []uint64{0}
			}
			ids := make([]uint64, 0, len(others))
			for _, o := range others {
				ids = append(ids, consensusID(o.ID))
			}
			return ids
		},
		Clock: consgroup.SystemClock(), Go: background,
		Plugin: func(h consensus.Host) consensus.Plugin { return raft.New(h, raft.Relayed) },
	})
	if err != nil {
		return err
	}
	if err := g.Start(); err != nil && !errors.Is(err, consgroup.ErrNotMember) {
		return err
	}
	a.group.node.Store(g)
	return nil
}

// refuseGroupState fails if this Node holds a group's state, whose
// restrictions it cannot apply without the group.
func (a *App) refuseGroupState(ctx context.Context) error {
	found, err := consgroup.Artifact(a.Consensus)
	if err != nil {
		return fmt.Errorf("app: cannot tell whether this Node holds a group's state: %w", err)
	}
	if found != "" {
		return fmt.Errorf("app: %s may be a consensus group's, which this Node cannot run without a consensus directory and an id of its own in the Network", found)
	}
	for _, collection := range []string{registrar.Collection, consgroup.LocalCollection} {
		if err := a.readRows(ctx, collection, func([]byte) error {
			return fmt.Errorf("app: collection %q holds a consensus group's state, which this Node cannot run without a consensus directory and an id of its own in the Network", collection)
		}); err != nil {
			return err
		}
	}
	return nil
}

// groupLoop ticks the group and keeps its status row up to date.
func (a *App) groupLoop(ctx context.Context, g *consgroup.Node) {
	defer g.Stop()
	t := time.NewTicker(consgroup.Tick)
	defer t.Stop()
	var last []byte
	var seeded atomic.Bool
	var nextSeed time.Time
	for i := 0; ; i++ {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		g.Tick()
		if i%statusEvery != 0 {
			continue
		}
		// A bound Network no longer seeds its document at Node startup.
		// Only its ready leader can introduce a new shipped policy. Keep
		// ticking while the proposal commits.
		if !seeded.Load() && !a.Witness && time.Now().After(nextSeed) && g.Bound() && g.Ready() {
			seeded.Store(true)
			nextSeed = time.Now().Add(30 * time.Second)
			a.turns.Go(func() {
				p, err := a.pluginsLoaded()
				if err != nil {
					seeded.Store(false)
					return
				}
				if p.compact == nil {
					return
				}
				if err := (&plugin.Grants{Registrar: g, Authority: g}).SeedInstance(ctx, p.compact.Manifest.ID); err != nil && ctx.Err() == nil {
					seeded.Store(false)
					slog.Warn("seeding automatic compaction policy failed", "err", err)
				}
			})
		}
		b := mustMarshal(groupStatus(g))
		if string(b) == string(last) {
			continue
		}
		if err := a.update(ctx, func(tx state.Tx) error { return tx.Put(consensusName, "status", b) }); err != nil {
			slog.Warn("publishing the consensus status failed", "err", err)
			continue
		}
		last = b
	}
}
