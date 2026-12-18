package app

import (
	"context"
	"encoding/binary"
	"errors"
	"log/slog"
	"sync/atomic"
	"time"

	keywire "github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/consensus"
	"github.com/Bowl42/vandra/internal/app/internal/consensus/raft"
	consgroup "github.com/Bowl42/vandra/internal/app/internal/group"
	"github.com/Bowl42/vandra/internal/app/internal/groupnet"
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
// id, if exactly one is.
func (a *App) consensusNode(id uint64) (keywire.NodeID, bool) {
	var found keywire.NodeID
	n := 0
	for _, o := range a.Nodes.Others() {
		if consensusID(o.ID) == id {
			found, n = o.ID, n+1
		}
	}
	return found, n == 1
}

// startGroup loads this Node's consensus group and runs it until ctx
// ends. A Node that holds none and has no other Node in its Network forms
// a group of itself, its only voter; any other waits to be added.
func (a *App) startGroup(ctx context.Context) error {
	if a.Consensus == "" || a.Nodes == nil {
		return nil
	}
	_, self := a.Nodes.Self()
	id := consensusID(self)
	if id == 0 {
		return errors.New("app: this Node's id cannot name it in a consensus group")
	}
	sender := groupnet.NewSender(ctx, a.deliverConsensus, a.turns.Go)
	g, err := consgroup.New(ctx, consgroup.Config{
		Self: id, Dir: a.Consensus, Store: groupStore{a}, Transport: groupTransport{a, sender},
		Clock: consgroup.SystemClock(), Go: a.turns.Go,
		Plugin: func(h consensus.Host) consensus.Plugin { return raft.New(h, raft.Relayed) },
	})
	if err != nil {
		return err
	}
	switch err := g.Start(); {
	case errors.Is(err, consgroup.ErrNotMember):
		if len(a.Nodes.Others()) == 0 {
			if err := g.Form(ctx, consensus.Epoch{N: 1, Node: id}, []consensus.Member{{ID: id, Role: consensus.Voter}}); err != nil {
				return err
			}
		}
	case err != nil:
		return err
	}
	a.group.node.Store(g)
	a.turns.Go(func() { a.groupLoop(ctx, g) })
	return nil
}

// groupLoop ticks the group and keeps its status row up to date.
func (a *App) groupLoop(ctx context.Context, g *consgroup.Node) {
	defer g.Stop()
	t := time.NewTicker(consgroup.Tick)
	defer t.Stop()
	var last []byte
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
