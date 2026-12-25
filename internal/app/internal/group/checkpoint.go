package group

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/openvandra/vandra/internal/app/internal/registrar"
)

// A checkpoint can extend a truncated path using archived creation
// manifests. Every link must match an already authenticated digest.
type Checkpoint struct {
	Local, Remote           [32]byte
	LocalLinks, RemoteLinks []RecoveryPlan
}

func extendHistory(network string, path []ancestor, links []RecoveryPlan) ([]ancestor, error) {
	if len(path) == 0 || len(links) > 64 {
		return nil, ErrEvidence
	}
	out := slices.Clone(path)
	for _, p := range links {
		if p.Network != network || p.validate() != nil || p.Epoch != out[0].Epoch || p.Digest() != out[0].Creation {
			return nil, ErrEvidence
		}
		out = append(slices.Clone(p.Lineage), out...)
	}
	return out, nil
}

func (n *Node) ResolveCheckpoint(ctx context.Context, principal string, proof Checkpoint) error {
	n.mu.Lock()
	a := n.repair.fence
	if a == nil || !a.Manual || a.Removed || n.repair.busy || principal == "" || len(principal) > registrar.MaxOp || a.Plan != proof.Remote {
		n.mu.Unlock()
		return ErrChanged
	}
	local := n.ancestry()
	run := n.incarnation
	n.mu.Unlock()
	if local[len(local)-1].Creation != proof.Local || len(proof.LocalLinks)+len(proof.RemoteLinks) > 64 {
		return ErrEvidence
	}
	left, err := extendHistory(a.Network, local, proof.LocalLinks)
	if err != nil {
		return err
	}
	right, err := extendHistory(a.Network, a.Pending.Plan.Lineage, proof.RemoteLinks)
	if err != nil || !intersects(left, right) {
		return ErrEvidence
	}
	resolved := *a
	resolved.Manual = false
	resolved.Checkpoint = digest(proof)
	resolved.Reviewer = principal
	b, err := json.Marshal(resolved)
	if err != nil || len(b) > 256<<10 {
		return registrar.ErrFull
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if run != n.incarnation || n.repair.fence != a || n.repair.busy {
		return ErrChanged
	}
	if err = n.cfg.Store.Update(ctx, func(tx registrar.Tx) error { return tx.Put(LocalCollection, "adoption", b) }); err != nil {
		return err
	}
	n.repair.fence = &resolved
	return nil
}
