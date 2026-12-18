package group

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"

	"github.com/Bowl42/vandra/internal/app/internal/consensus"
	"github.com/Bowl42/vandra/internal/app/internal/registrar"
)

// joinFile records a join whose snapshot has not arrived: a restart
// before it resumes the join.
const joinFile = "join.json"

// ErrNotInConfiguration is a join whose members do not include this Node.
var ErrNotInConfiguration = errors.New("group: the configuration to join does not include this Node")

type joinState struct {
	Epoch   consensus.Epoch    `json:"epoch"`
	Members []consensus.Member `json:"members"`
}

// Join starts this Node as a new member of a group whose leader will
// add it: its plugin waits, with an empty log, for the snapshot. The
// machine it held is dropped first, so its ledger answers nothing in the
// new group and it is not fresh until the snapshot is installed.
func (n *Node) Join(epoch consensus.Epoch, members []consensus.Member) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	if err := Validate(members); err != nil {
		return err
	}
	if !slices.ContainsFunc(members, func(m consensus.Member) bool { return m.ID == n.cfg.Self }) {
		return ErrNotInConfiguration
	}
	if err := n.asWitness(members); err != nil {
		return err
	}
	n.cons.Stop()
	n.volatile()
	// Dropped before the join is recorded: a Node that stops between the
	// two holds neither and joins again.
	err := n.cfg.Store.Update(context.Background(), func(tx registrar.Tx) error { return tx.Drop(registrar.Collection) })
	if err != nil {
		return err
	}
	n.m, n.lastSnap, n.snapBytes = nil, 0, 0
	if err := n.recordNetwork(); err != nil {
		return err
	}
	if err := n.forgetHashes(); err != nil {
		return err
	}
	js := joinState{Epoch: epoch, Members: members}
	b, err := json.Marshal(js)
	if err != nil {
		return err
	}
	if err := writeSynced(filepath.Join(n.cfg.Dir, joinFile), b); err != nil {
		return err
	}
	n.join = &js
	return n.cons.Start(consensus.Start{Dir: n.cfg.Dir, Epoch: epoch, Self: n.cfg.Self, Members: members, Force: true})
}

// resumeJoin starts the plugin on the join's log. A crash after the join
// was recorded and before the log was formatted for it leaves the log of
// the group this Node left: it is formatted again.
func (n *Node) resumeJoin() error {
	start := consensus.Start{Dir: n.cfg.Dir, Epoch: n.join.Epoch, Self: n.cfg.Self, Members: n.join.Members}
	if err := n.cons.Start(start); err != nil {
		return err
	}
	if n.cons.Status().Epoch == n.join.Epoch {
		return nil
	}
	n.cons.Stop()
	n.volatile()
	start.Force = true
	return n.cons.Start(start)
}

// loadJoin reads a join a restart is to resume; one whose machine was
// stored is finished.
func (n *Node) loadJoin() error {
	b, err := os.ReadFile(filepath.Join(n.cfg.Dir, joinFile))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if n.m != nil {
		return n.joined()
	}
	var js joinState
	if err := json.Unmarshal(b, &js); err != nil {
		return err
	}
	n.join = &js
	return nil
}

// joined ends a join once its machine is stored.
func (n *Node) joined() error {
	n.join = nil
	err := os.Remove(filepath.Join(n.cfg.Dir, joinFile))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}
