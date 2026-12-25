package group

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/openvandra/vandra/internal/app/internal/registrar"
	"os"
	"path/filepath"

	"github.com/openvandra/vandra/internal/app/internal/consensus"
)

// hashesFile keeps the state hashes and a divergence across restarts: a
// restart neither forgets a divergence nor the hashes to find one.
const hashesFile = "hashes.json"

type savedHashes struct {
	Epoch    consensus.Epoch     `json:"epoch"`
	Diverged bool                `json:"diverged"`
	Hashes   map[uint64][32]byte `json:"hashes"`
}

func (n *Node) loadHashes() error {
	b, err := os.ReadFile(filepath.Join(n.cfg.Dir, hashesFile))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var s savedHashes
	if err := json.Unmarshal(b, &s); err != nil {
		return err
	}
	if n.m != nil && (s.Epoch != (consensus.Epoch{}) || n.repair.installed != nil) && s.Epoch != n.m.Epoch {
		return ErrEvidence
	}
	n.diverged = s.Diverged
	if len(s.Hashes) <= keptHashes {
		for i, h := range s.Hashes {
			n.hashes[i] = h
		}
	}
	return nil
}

// saveHashes writes what changed since the last save.
func (n *Node) saveHashes() error {
	if !n.hashesDirty {
		return nil
	}
	if n.cfg.LoadLocal != nil {
		if n.m == nil && n.join == nil {
			return nil
		}
		err := n.cfg.Store.Update(context.Background(), func(tx registrar.Tx) error { return n.putAuthority(tx, n.m, n.join, false) })
		if err == nil {
			n.hashesDirty = false
		}
		return err
	}
	var epoch consensus.Epoch
	if n.m != nil {
		epoch = n.m.Epoch
	}
	b, err := json.Marshal(savedHashes{Epoch: epoch, Diverged: n.diverged, Hashes: n.hashes})
	if err != nil {
		return err
	}
	if err := writeSynced(filepath.Join(n.cfg.Dir, hashesFile), b); err != nil {
		return err
	}
	n.hashesDirty = false
	return nil
}

// forgetHashes drops the hashes and any divergence of a group this Node
// leaves for a new one.
func (n *Node) forgetHashes() error {
	clear(n.hashes)
	n.diverged, n.hashesDirty = false, true
	return n.saveHashes()
}
