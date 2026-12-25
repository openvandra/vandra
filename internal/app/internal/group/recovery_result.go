package group

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/openvandra/vandra/internal/app/internal/consensus"
	"github.com/openvandra/vandra/internal/app/internal/registrar"
)

// RecoveryResult is the local installation receipt, scoped to its caller.
type RecoveryResult struct {
	Request   RecoveryRequest
	Epoch     consensus.Epoch
	Digest    [32]byte
	Ready     bool
	Completed int64
}

func (d decision) result() RecoveryResult {
	return RecoveryResult{Request: d.Plan.RecoveryRequest, Epoch: d.Plan.Epoch, Digest: d.Plan.Digest(), Ready: d.Ready, Completed: d.Completed}
}
func (r RecoveryResult) key() opKey { return opKey{r.Request.Principal, r.Request.Op} }
func (r RecoveryResult) row() string {
	return fmt.Sprintf("recovery-%x", digest([2]string{r.Request.Principal, r.Request.Op}))
}

func (n *Node) RecoveryResult(principal, op string) (RecoveryResult, bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.recoveryResult(opKey{principal, op})
}
func (n *Node) recoveryResult(k opKey) (RecoveryResult, bool) {
	if d := n.repair.installed; d != nil && d.Plan.Op == k.op && d.Plan.Principal == k.principal {
		return d.result(), true
	}
	r, ok := n.repair.history[k]
	return r, ok && r.Completed > time.Now().Add(-24*time.Hour).UnixMilli()
}

// Move completed work into history in the same transaction as its successor.
func (n *Node) archiveResult(tx registrar.Tx) error {
	d := n.repair.installed
	if d == nil || d.Plan.Epoch.Node != n.cfg.Self {
		return nil
	}
	r := d.archived()
	cutoff := time.Now().Add(-24 * time.Hour).UnixMilli()
	count, total, size := 0, 0, 0
	for _, old := range n.repair.history {
		if old.Completed <= cutoff {
			if err := tx.Delete(LocalCollection, old.row()); err != nil {
				return err
			}
			continue
		}
		total++
		size += old.size()
		if old.Request.Principal == r.Request.Principal {
			count++
		}
	}
	if count >= 1024 || total >= 16384 || size+r.size() > 4<<20 {
		return registrar.ErrFull
	}
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	return tx.Put(LocalCollection, r.row(), b)
}
func (r RecoveryResult) size() int { b, _ := json.Marshal(r); return len(b) + len(r.row()) }

func (d decision) archived() RecoveryResult {
	r := d.result()
	if !r.Ready {
		r.Completed = time.Now().UnixMilli()
	}
	return r
}
