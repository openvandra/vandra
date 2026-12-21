package group

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/Bowl42/vandra/internal/app/internal/consensus"
	"github.com/Bowl42/vandra/internal/app/internal/registrar"
	"os"
	"path/filepath"
	"slices"
)

// networkFile names the Network the group in this directory is of.
const networkFile = "network"

// ofNetwork reports whether the group in the directory, if any, is of
// this Node's Network.
func (n *Node) ofNetwork() (bool, error) {
	b, err := os.ReadFile(filepath.Join(n.cfg.Dir, networkFile))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err == nil && string(b) != n.cfg.Network && n.cfg.LoadLocal != nil {
		return false, ErrEvidence
	}
	return err == nil && string(b) == n.cfg.Network, err
}

// recordNetwork records this Node's Network before a group is formed or
// joined in it.
func (n *Node) recordNetwork() error {
	if n.cfg.Network == "" {
		return errors.New("group: no Network to record the group under")
	}
	return writeSynced(filepath.Join(n.cfg.Dir, networkFile), []byte(n.cfg.Network))
}

// Empty snapshot directories are created by openSnapshots on standalone Nodes.
func HasArtifacts(dir string) (bool, error) {
	if dir == "" {
		return false, nil
	}
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	for _, e := range entries {
		if e.Name() != "snapshots" {
			return true, nil
		}
		files, err := os.ReadDir(filepath.Join(dir, e.Name()))
		if err != nil || len(files) > 0 {
			return true, err
		}
	}
	return false, nil
}

type authority struct {
	Network string
	Join    *joinState
	Hashes  savedHashes
}

func (n *Node) putAuthority(tx registrar.Tx, m *registrar.Machine, j *joinState, reset bool) error {
	if n.cfg.LoadLocal == nil {
		return nil
	}
	a := authority{Network: n.cfg.Network, Join: j}
	if m != nil {
		a.Hashes.Epoch = m.Epoch
		if !reset {
			a.Hashes.Hashes = n.hashes
			a.Hashes.Diverged = n.diverged
		}
	}
	b, err := json.Marshal(a)
	if err != nil {
		return err
	}
	return tx.Put(LocalCollection, "authority", b)
}
func (n *Node) restoreAuthority(ctx context.Context, m *registrar.Machine, rows int) (bool, error) {
	local, err := n.cfg.LoadLocal(ctx)
	if err != nil {
		return false, err
	}
	if b, ok := local["authority"]; ok {
		var a authority
		if json.Unmarshal(b, &a) != nil || a.Network != n.cfg.Network || a.Network == "" || len(a.Hashes.Hashes) > keptHashes {
			return false, ErrEvidence
		}
		if m == nil {
			if rows != 0 || a.Join == nil || Validate(a.Join.Members) != nil || !consensus.ValidRaftID(a.Join.Nonce) || len(a.Hashes.Hashes) > 0 || a.Hashes.Diverged || a.Hashes.Epoch != (consensus.Epoch{}) || !slices.ContainsFunc(a.Join.Members, func(m consensus.Member) bool { return m.ID == n.cfg.Self && m.Raft == a.Join.Nonce }) {
				return false, ErrEvidence
			}
			n.join = a.Join
		} else if a.Join != nil || a.Hashes.Epoch != m.Epoch {
			return false, ErrEvidence
		}
		n.diverged = a.Hashes.Diverged
		for i, h := range a.Hashes.Hashes {
			if i > m.Applied {
				return false, ErrEvidence
			}
			n.hashes[i] = h
		}
		return true, nil
	}
	mine, err := n.ofNetwork()
	if err != nil {
		return false, err
	}
	if !mine {
		evidence, err := HasArtifacts(n.repair.root)
		if err != nil {
			return false, err
		}
		if evidence || rows != 0 || len(local) != 0 {
			return false, ErrEvidence
		}
		return false, nil
	}
	n.m = m
	if err := n.loadHashes(); err != nil {
		return false, err
	}
	if m == nil {
		if err := n.loadJoin(); err != nil {
			return false, err
		}
		if n.join == nil || rows != 0 {
			return false, ErrEvidence
		}
	}
	return true, n.cfg.Store.Update(ctx, func(tx registrar.Tx) error { return n.putAuthority(tx, m, n.join, false) })
}
