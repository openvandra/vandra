package group

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/openvandra/vandra/internal/app/internal/consensus"
	"github.com/openvandra/vandra/internal/app/internal/registrar"
	"os"
	"path/filepath"
	"slices"
	"strings"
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
		return false, fmt.Errorf("%w: %s names another Network", ErrEvidence, filepath.Join(n.cfg.Dir, networkFile))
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

// Artifact is the path of a file in dir that may be a group's, empty if
// there is none. Every name counts but those a group never writes, so one
// this version does not know is taken for a group's. A Node in no group has
// an empty snapshots directory, made by openSnapshots.
func Artifact(dir string) (string, error) {
	if dir == "" {
		return "", nil
	}
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	for _, e := range entries {
		path := filepath.Join(dir, e.Name())
		if foreign(e.Name()) {
			continue
		}
		if e.Name() != "snapshots" {
			return path, nil
		}
		files, err := os.ReadDir(path)
		if err != nil {
			return "", err
		}
		for _, f := range files {
			if !foreign(f.Name()) {
				return filepath.Join(path, f.Name()), nil
			}
		}
	}
	return "", nil
}

// foreign reports a name that only a file manager or another program
// leaves: a group writes no hidden file and none of Windows' own.
func foreign(name string) bool {
	return strings.HasPrefix(name, ".") || strings.EqualFold(name, "desktop.ini") || strings.EqualFold(name, "thumbs.db")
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
		found, err := Artifact(n.repair.root)
		switch {
		case err != nil:
			return false, err
		case found != "":
			return false, fmt.Errorf("%w: %s is there, but not what says which group it is of", ErrEvidence, found)
		case rows != 0:
			return false, fmt.Errorf("%w: collection %q holds rows of no known group", ErrEvidence, registrar.Collection)
		case len(local) != 0:
			return false, fmt.Errorf("%w: collection %q holds rows of no known group", ErrEvidence, LocalCollection)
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
