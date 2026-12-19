package group

import (
	"context"
	"crypto/rand"
	"encoding/binary"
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
	// Nonce names this join in the log formatted for it: a restart
	// tells that log from one it held before.
	Nonce uint64 `json:"nonce"`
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
	if err := asked(members); err != nil {
		return err
	}
	if !slices.ContainsFunc(members, func(m consensus.Member) bool { return m.ID == n.cfg.Self }) {
		return ErrNotInConfiguration
	}
	if err := n.asWitness(members, false); err != nil {
		return err
	}
	if err := n.wasMember(epoch); err != nil {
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
	var nonce [8]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return err
	}
	js := joinState{Epoch: epoch, Members: members, Nonce: binary.BigEndian.Uint64(nonce[:]) | 1}
	b, err := json.Marshal(js)
	if err != nil {
		return err
	}
	if err := writeSynced(filepath.Join(n.cfg.Dir, joinFile), b); err != nil {
		return err
	}
	n.join = &js
	return n.startJoin(consensus.Start{Dir: n.cfg.Dir, Epoch: epoch, Self: n.cfg.Self, Members: members, Force: true, Join: js.Nonce})
}

// startJoin starts the plugin on the join's log and records the epoch:
// this Node is a member of it from now on, even before it is admitted.
func (n *Node) startJoin(s consensus.Start) error {
	if err := n.cons.Start(s); err != nil {
		return err
	}
	if err := n.recordEpoch(s.Epoch); err != nil {
		n.cons.Stop()
		return err
	}
	return nil
}

// resumeJoin starts the plugin on the join's log. A crash after the join
// was recorded and before the log was formatted for it leaves the log of
// the group this Node left, even of the same epoch: the plugin formats a
// log not formatted for this join again.
func (n *Node) resumeJoin() error {
	if err := n.asWitness(n.join.Members, false); err != nil {
		return err
	}
	return n.startJoin(consensus.Start{Dir: n.cfg.Dir, Epoch: n.join.Epoch, Self: n.cfg.Self, Members: n.join.Members, Join: n.join.Nonce})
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
