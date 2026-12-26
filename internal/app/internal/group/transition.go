package group

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/openvandra/vandra/internal/app/internal/consensus"
	"github.com/openvandra/vandra/internal/app/internal/registrar"
)

type decision struct {
	Removed   bool
	Completed int64
	Joined    map[uint64]uint64
	Added     *consensus.SnapshotRef
	Excluded  map[uint64]bool
	Plan      RecoveryPlan
	Signature []byte
	Left      []uint64
	Ready     bool
}

func (d decision) verify(network string) bool {
	p := d.Plan
	h := p.Digest()
	return p.Network == network && p.validate() == nil && len(d.Left) <= maxPeers && len(p.Public) == ed25519.PublicKeySize && ed25519.Verify(p.Public, h[:], d.Signature)
}

func (n *Node) epochDir(e consensus.Epoch) string {
	return filepath.Join(n.repair.root, fmt.Sprintf("epoch-%x-%x", e.N, e.Node))
}

func (n *Node) loadTransition(ctx context.Context, m *registrar.Machine) error {
	if n.cfg.LoadLocal == nil {
		return nil
	}
	rows, err := n.cfg.LoadLocal(ctx)
	if err != nil {
		return err
	}
	if err := n.restorePreparation(ctx, rows); err != nil {
		return err
	}
	n.repair.reservations = map[uint64]reservation{}
	if b, ok := rows["adoption"]; ok {
		var a adoption
		if json.Unmarshal(b, &a) != nil || a.Network != n.cfg.Network || !consensus.ValidRaftID(a.Raft) || a.Pending == nil || !a.Pending.verify(n.cfg.Network) || a.Pending.Plan.Digest() != a.Plan || a.Pending.Plan.Epoch != a.Epoch || m == nil || !m.Epoch.Less(a.Epoch) {
			return ErrEvidence
		}
		n.repair.fence = &a
	}
	n.repair.history = map[opKey]RecoveryResult{}
	historyBytes := 0
	for k, b := range rows {
		if strings.HasPrefix(k, "recovery-") {
			var r RecoveryResult
			historyBytes += len(k) + len(b)
			if historyBytes > 4<<20 || len(n.repair.history) >= 16384 || json.Unmarshal(b, &r) != nil || r.row() != k || r.Completed <= 0 {
				return ErrEvidence
			}
			n.repair.history[r.key()] = r
			continue
		}
		if !strings.HasPrefix(k, "reserve-") {
			continue
		}
		var r reservation
		if json.Unmarshal(b, &r) != nil || k != fmt.Sprintf("reserve-%x", r.Epoch.Node) || len(n.repair.reservations) >= maxPeers || !consensus.ValidRaftID(r.Raft) {
			return ErrEvidence
		}
		if r.Plan != [32]byte{} || r.Expires > time.Now().UnixMilli() {
			n.repair.reservations[r.Epoch.Node] = r
		}
	}
	if m != nil {
		n.local.provisional = true
	}
	b, ok := rows["transition"]
	if !ok {
		return nil
	}
	var d decision
	if len(b) > 256<<10 || json.Unmarshal(b, &d) != nil || !d.verify(n.cfg.Network) || m == nil || d.Plan.Epoch != m.Epoch {
		return ErrEvidence
	}
	preimage := d.Plan
	preimage.Image = [32]byte{}
	if !m.RecoveryMatches(preimage.Digest()) {
		return ErrEvidence
	}
	n.repair.installed = &d
	n.cfg.Dir = n.epochDir(m.Epoch)
	n.snaps, err = openSnapshots(n.cfg.Dir)
	if err != nil {
		return err
	}
	return nil
}

// stageWrite is the time given to write an installed epoch. Its rows are at
// most the 16 MiB image, written to the store's log and again to its tables:
// about half a minute on a disk that manages 1 MiB/s, and as much again to
// spare. A wait for the store's own lock can take longer than it.
const stageWrite = time.Minute

// Stage a new log under its own directory. No message can reach it before
// the durable pointer switch. A restart always opens that log without Force.
// c is the creator's own round, whose missing Nodes must still be silent when
// it commits; it is nil for a Node that installs a signed decision.
func (n *Node) stage(ctx context.Context, d decision, image []byte, token cut, audit []byte, c *candidate) error {
	p := d.Plan
	planDigest := p.Digest()
	ref := consensus.SnapshotRef{Epoch: p.Epoch, Term: 1, Index: max(1, p.Base), Digest: p.Image, Members: p.Members}
	if d.Added != nil {
		ref = *d.Added
	}
	if !d.verify(n.cfg.Network) || !token.Epoch.Less(p.Epoch) || sha256.Sum256(image) != ref.Digest || ref.Epoch != p.Epoch || ref.Term == 0 || ref.Index < max(1, p.Base) || Validate(ref.Members) != nil {
		return ErrEvidence
	}
	m, err := registrar.DecodeMachine(image)
	if err != nil || m.Epoch != p.Epoch || m.Applied != ref.Index || d.Added == nil && !m.Recovering() {
		return ErrEvidence
	}
	preimage := p
	preimage.Image = [32]byte{}
	if !m.RecoveryMatches(preimage.Digest()) {
		return ErrEvidence
	}
	n.mu.Lock()
	n.local.mu.Lock()
	held := n.local.held
	valid := token == n.cutLocked() && !n.local.closed() && n.m != nil && n.m.Epoch == token.Epoch && n.m.Epoch.Less(p.Epoch)
	n.local.mu.Unlock()
	if d.Added != nil {
		a := n.repair.fence
		valid = valid && a != nil && a.Plan == planDigest && slices.ContainsFunc(ref.Members, func(m consensus.Member) bool {
			return m.ID == n.cfg.Self && m.Role == consensus.Learner && m.Raft == a.Raft
		})
	}
	n.mu.Unlock()
	if !valid {
		return ErrChanged
	}
	// Held state is copy-on-write and the final cut rechecks its version.
	// Neither a sealed relay nor a sibling adoption may strand a tombstone.
	if !m.CoversRetirements(held) {
		return ErrEvidence
	}
	dir := n.epochDir(p.Epoch)
	if err = os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	if err = syncDir(n.repair.root); err != nil {
		return err
	}
	if len(audit) == 0 || len(audit) > maxRecoveryAudit {
		return ErrEvidence
	}
	if err = writeSynced(filepath.Join(dir, "lost-operations"), audit); err != nil {
		return err
	}
	if err = writeSynced(filepath.Join(dir, "bootstrap"), image); err != nil {
		return err
	}
	snaps, err := openSnapshots(dir)
	if err != nil {
		return err
	}
	if _, err = snaps.put(image); err != nil {
		return err
	}
	staged := &Node{cfg: n.cfg, snaps: snaps, m: m}
	staged.cfg.Dir = dir
	staged.volatile()
	if err = staged.cons.Start(consensus.Start{Dir: dir, Epoch: p.Epoch, Self: n.cfg.Self, Members: ref.Members, Snapshot: ref, Force: true, Applied: m.Applied}); err != nil {
		return err
	}
	staged.cons.Stop()
	if err = syncDir(dir); err != nil {
		return err
	}
	data, err := json.Marshal(d)
	if err != nil || len(data) > 256<<10 {
		return registrar.ErrFull
	}
	prepared := preparedRows{}
	if err = m.Save(prepared); err != nil {
		return err
	}
	view := m.AppliedView()
	view.Shadow(held)
	n.mu.Lock()
	defer n.mu.Unlock()
	l := &n.local
	l.mu.Lock()
	if n.cutLocked() != token || l.closed() || n.repair.fence != nil && (n.repair.fence.Plan != planDigest || n.repair.fence.Manual || n.repair.fence.Removed) {
		l.mu.Unlock()
		return ErrChanged
	}
	if c != nil && n.heardAny(c.plan.Missing, c.began) {
		l.mu.Unlock()
		return ErrChanged
	}
	r := n.repair.reservations[p.Epoch.Node]
	if d.Added != nil {
		a := n.repair.fence
		if a == nil || a.Plan != planDigest || !slices.ContainsFunc(ref.Members, func(m consensus.Member) bool {
			return m.ID == n.cfg.Self && m.Role == consensus.Learner && m.Raft == a.Raft
		}) {
			l.mu.Unlock()
			return ErrEvidence
		}
	} else if r.Aborted || r.Plan != planDigest || !bytes.Equal(r.Key, p.Public) || !slices.ContainsFunc(p.Members, func(member consensus.Member) bool { return member.ID == n.cfg.Self && member.Raft == r.Raft }) {
		l.mu.Unlock()
		return ErrEvidence
	}
	if err = ended(ctx); err != nil {
		l.mu.Unlock()
		return err
	}
	// An attempt of this Node's own that another decision overtook still has
	// its seals to take back, here and on its members: a higher one outlives
	// this install. heal goes on with it.
	own := n.repair.preparing != nil && n.repair.preparing.Reservation.Plan == planDigest
	write, stop := outlasting(ctx, stageWrite)
	defer stop()
	err = n.cfg.Store.Update(write, func(tx registrar.Tx) error {
		if err := tx.Drop(registrar.Collection); err != nil {
			return err
		}
		if err := n.putAuthority(tx, m, nil, true); err != nil {
			return err
		}
		for id, b := range prepared {
			if err := tx.Put(registrar.Collection, id, b); err != nil {
				return err
			}
		}
		for id, r := range n.repair.reservations {
			if !p.Epoch.Less(r.Epoch) {
				if err := tx.Delete(LocalCollection, fmt.Sprintf("reserve-%x", id)); err != nil {
					return err
				}
			}
		}
		if n.repair.fence != nil {
			if err := tx.Delete(LocalCollection, "adoption"); err != nil {
				return err
			}
		}
		if own {
			if err := tx.Delete(LocalCollection, "preparing"); err != nil {
				return err
			}
		}
		if err := tx.Put(LocalCollection, "serial", []byte(fmt.Sprint(n.repair.serial))); err != nil {
			return err
		}
		if err := n.archiveResult(tx); err != nil {
			return err
		}
		return tx.Put(LocalCollection, "transition", data)
	})
	if err != nil {
		l.uncertain = true
		l.mu.Unlock()
		n.fail(err)
		return err
	}
	l.provisional = true
	l.view = view
	l.mu.Unlock()
	n.cons.Stop()
	n.volatile()
	n.cfg.Dir, n.snaps, n.m, n.lastSnap = dir, snaps, m, m.Applied
	if own {
		n.repair.preparing = nil
	}
	n.repair.fence = nil
	n.join = nil
	n.hashes = map[uint64][32]byte{}
	n.diverged, n.hashesDirty = false, false
	if prior := n.repair.installed; prior != nil && prior.Plan.Epoch.Node == n.cfg.Self {
		if n.repair.history == nil {
			n.repair.history = map[opKey]RecoveryResult{}
		}
		cutoff := time.Now().Add(-24 * time.Hour).UnixMilli()
		for key, r := range n.repair.history {
			if r.Completed <= cutoff {
				delete(n.repair.history, key)
			}
		}
		r := prior.archived()
		n.repair.history[r.key()] = r
	}
	n.repair.installed = &d
	for id, r := range n.repair.reservations {
		if !p.Epoch.Less(r.Epoch) {
			delete(n.repair.reservations, id)
		}
	}
	if err = n.cons.Start(consensus.Start{Dir: dir, Epoch: p.Epoch, Self: n.cfg.Self, Applied: m.Applied}); err != nil {
		n.fail(err)
		return err
	}
	return nil
}

type preparedRows map[string][]byte

func (p preparedRows) Put(_, id string, b []byte) error { p[id] = b; return nil }
func (p preparedRows) Delete(_, id string) error        { delete(p, id); return nil }
func (p preparedRows) Drop(string) error                { clear(p); return nil }

func (n *Node) ExecuteRecovery(ctx context.Context, req RecoveryRequest, consent [32]byte) (consensus.Epoch, error) {
	if err := n.ownRound(); err != nil {
		return consensus.Epoch{}, err
	}
	defer n.releaseRound()
	n.mu.Lock()
	if r, ok := n.recoveryResult(opKey{req.Principal, req.Op}); ok {
		current := n.m.Epoch
		n.mu.Unlock()
		if r.Digest != consent || r.Request != req {
			return consensus.Epoch{}, registrar.ErrOpConflict
		}
		if current != r.Epoch {
			if !r.Ready {
				return r.Epoch, ErrChanged
			}
			return r.Epoch, nil
		}
		return r.Epoch, n.awaitReady(ctx, r.Epoch)
	}
	prior, key, until := n.repair.preview, n.repair.key, n.repair.until
	n.mu.Unlock()
	if prior == nil || prior.RecoveryRequest != req || prior.Digest() != consent || time.Now().After(until) {
		return consensus.Epoch{}, ErrChanged
	}
	c, err := n.round(ctx, *prior)
	if err != nil {
		return consensus.Epoch{}, err
	}
	if c.plan.Digest() != consent || time.Now().After(until) {
		return consensus.Epoch{}, ErrChanged
	}
	sealing, stop := context.WithTimeout(ctx, sealWindow)
	err = c.reserveMembers(sealing, n, "seal")
	if err == nil {
		// The last answer may have come after the window closed.
		err = ended(sealing)
	}
	stop()
	if err != nil {
		n.abortAttempt(c.plan)
		return consensus.Epoch{}, err
	}
	d := decision{Plan: c.plan, Signature: ed25519.Sign(key, consent[:]), Left: slices.Clone(n.cfg.Peers())}
	if err = n.stage(ctx, d, c.image, c.cut, c.audit, &c); err != nil {
		n.abortAttempt(c.plan)
		return consensus.Epoch{}, err
	}
	return c.plan.Epoch, n.awaitReady(ctx, c.plan.Epoch)
}

func (n *Node) awaitReady(ctx context.Context, e consensus.Epoch) error {
	t := time.NewTicker(Tick)
	defer t.Stop()
	for {
		n.mu.Lock()
		stale := n.m == nil || n.m.Epoch != e || n.failed != nil
		ready := !n.local.provisional
		n.mu.Unlock()
		if stale {
			return ErrChanged
		}
		if ready {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
		}
	}
}
