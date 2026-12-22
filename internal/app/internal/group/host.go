package group

import (
	"context"
	"fmt"
	"slices"

	"github.com/Bowl42/vandra/internal/app/internal/consensus"
	"github.com/Bowl42/vandra/internal/app/internal/registrar"
)

// host is the kernel as the plugin sees it. The plugin calls it from
// inside Tick, Recv and Propose, with n.mu held.
type host struct{ n *Node }

var _ consensus.Host = host{}

func (h host) Send(to uint64, msg []byte) { h.n.cfg.Transport.Send(to, envelope(kindRaft, msg)) }

func (h host) Status(s consensus.Status) { h.n.status = s }

func (h host) ReadIndex(ctx []byte, index uint64) { h.n.readIndex(string(ctx), index) }

func (h host) Committed(ents []consensus.Entry) { h.n.committed(ents) }

func (h host) Fetch(from uint64, ref consensus.SnapshotRef) error { return h.n.fetch(from, ref) }

func (h host) Install(ref consensus.SnapshotRef) error { return h.n.install(ref) }

func (h host) Leads(id, raft, term uint64) bool { return h.n.vouched(id, raft, term) }

// Failed stops the kernel with its plugin: a Node whose log failed is not
// fresh and answers nothing until it is restarted.
func (h host) Failed(err error) { h.n.fail(fmt.Errorf("group: consensus log: %w", err)) }

// applied is one proposal's outcome, to answer its waiters once the
// batch is durable.
type applied struct {
	key opKey
	res registrar.Result
	dig string
}

// committed applies entries in order in one transaction of the store,
// with the index applied, skipping indexes already applied. Waiters are
// answered only once that transaction is durable.
func (n *Node) committed(ents []consensus.Entry) {
	if n.failed != nil || len(ents) == 0 {
		return
	}
	epoch := n.cons.Status().Epoch
	fresh := false
	if n.m == nil || n.m.Epoch != epoch {
		// Only an epoch started from an empty state sends entries before
		// a snapshot, and those start at index 1.
		if ents[0].Index != 1 {
			n.fail(fmt.Errorf("group: entry %d of epoch %v before its snapshot", ents[0].Index, epoch))
			return
		}
		n.m, fresh = registrar.NewMachine(epoch), true
	}
	s := n.cons.Status()
	n.revalidate(s.Conf, n.cons.Members(), s.Joint)
	var done []applied
	err := n.cfg.Store.Update(context.Background(), func(tx registrar.Tx) error {
		for _, e := range ents {
			if e.Index <= n.m.Applied {
				continue
			}
			n.m.Reconcile(e.Term)
			if s.Leads && e.Term == s.Term {
				n.readyTerm = e.Term
			}
			n.snapBytes += len(e.Data)
			p, ok := registrar.DecodeProposal(e.Data)
			if !ok {
				n.m.Skip(e.Index)
			} else {
				res := n.m.Apply(e.Index, p)
				done = append(done, applied{opKey{p.Principal, p.Op}, res, p.Command.Digest()})
			}
			if e.Index == s.Conf && !s.Joint {
				if err := n.m.CommitMembership(e.Index, n.cons.Members()); err != nil {
					return err
				}
			}
			if e.Index%hashEvery == 0 {
				n.remember()
			}
		}
		if fresh || n.hashesDirty {
			if err := n.putAuthority(tx, n.m, nil, false); err != nil {
				return err
			}
		}
		if fresh {
			return n.m.Save(tx)
		}
		return n.m.Flush(tx)
	})
	if err == nil && n.cfg.LoadLocal != nil {
		n.hashesDirty = false
	}
	if err == nil && n.repair.installed != nil {
		err = n.reconcileInvitations()
	}
	if err == nil && fresh && n.join != nil {
		err = n.joined()
	}
	if err == nil {
		err = n.saveHashes()
	}
	if err == nil {
		// A change applied that gives this witness another role.
		err = n.asWitness(n.cons.Members(), true)
	}
	if err != nil {
		n.fail(err)
		return
	}
	n.publishApplied()
	for _, a := range done {
		n.answer(a)
	}
	n.serveReads()
	n.maybeSnapshot()
}

// fetch makes sure the snapshot ref names is here and is the state it
// names. A blob not yet here is fetched in the background and the
// snapshot refused for now: raft sends it again, and by then it is.
func (n *Node) fetch(from uint64, ref consensus.SnapshotRef) error {
	body, ok := n.snaps.get(ref.Digest)
	if !ok {
		n.snaps.download(n, from, ref.Digest)
		return errNotYet
	}
	_, err := validSnapshot(body, ref)
	return err
}

// validSnapshot decodes a fetched body and checks it is the state ref
// names, in a valid configuration.
func validSnapshot(body []byte, ref consensus.SnapshotRef) (*registrar.Machine, error) {
	m, err := registrar.DecodeMachine(body)
	if err != nil {
		return nil, fmt.Errorf("group: snapshot: %w", err)
	}
	if m.Epoch != ref.Epoch || m.Applied != ref.Index {
		return nil, fmt.Errorf("group: snapshot at %v/%d, its ref says %v/%d", m.Epoch, m.Applied, ref.Epoch, ref.Index)
	}
	if err := Validate(ref.Members); err != nil {
		return nil, fmt.Errorf("group: snapshot configuration: %w", err)
	}
	return m, nil
}

// contains says whether the applied state already holds ref's: the
// state never goes back, and the entries after ref up to the applied
// index, delivered again, are skipped.
func (n *Node) contains(ref consensus.SnapshotRef) bool {
	return n.m != nil && n.m.Epoch == ref.Epoch && ref.Index <= n.m.Applied
}

// install makes a fetched snapshot the applied state, with its index, in
// one transaction. One the state contains, which a kernel ahead of its
// log after a crash may be sent, is checked and kept like any other, as
// the log will name it, and leaves the state as it is.
func (n *Node) install(ref consensus.SnapshotRef) error {
	body, ok := n.snaps.get(ref.Digest)
	if !ok {
		return errNotYet
	}
	m, err := validSnapshot(body, ref)
	if err == nil {
		err = n.asWitness(ref.Members, true)
	}
	if err != nil {
		return err
	}
	if err := n.snaps.keep(ref.Digest); err != nil {
		n.failed = err
		return err
	}
	n.revalidate(ref.Index, ref.Members, n.cons.Status().Joint)
	if n.contains(ref) {
		return nil
	}
	if err := n.saveReplacement(m); err != nil {
		return err
	}
	if n.join != nil {
		if err := n.joined(); err != nil {
			n.failed = err
			return err
		}
	}
	n.m, n.lastSnap, n.snapBytes = m, ref.Index, 0
	if err := n.reconcileInvitations(); err != nil {
		n.fail(err)
		return err
	}
	n.publishApplied()
	if m.Applied%hashEvery == 0 {
		n.remember()
	}
	return nil
}

func (n *Node) revalidate(conf uint64, members []consensus.Member, joint bool) {
	if n.cfg.LoadLocal == nil {
		return
	}
	raft := n.cons.Status().Raft
	if !joint && n.local.conf == conf && slices.ContainsFunc(members, func(m consensus.Member) bool { return m.ID == n.cfg.Self && m.Raft == raft }) {
		return
	}
	n.local.mu.Lock()
	n.repair.version++
	n.local.conf = conf
	n.local.provisional = true
	n.local.mu.Unlock()
	for id, r := range n.reads {
		r.finish(registrar.Entry{}, registrar.ErrUnavailable)
		delete(n.reads, id)
	}
	n.repair.barrier = nil
}

// Publish the reduced overlay only with its covering snapshot. A crash
// before the transaction must leave every old denial in force. The fold,
// encoding and shadowed view are prepared off the local gate; under it
// only the version check, the transaction and publication remain.
func (n *Node) saveReplacement(m *registrar.Machine) error {
	prepared := preparedRows{}
	if err := m.Save(prepared); err != nil {
		return err
	}
	if n.cfg.LoadLocal == nil {
		return n.writeReplacement(m, prepared, nil)
	}
	// n.m is stable while the caller holds n.mu.
	var applied *registrar.Restrictions
	if n.m != nil {
		a := n.m.Restrictions()
		if err := m.RemoveCovered(&a); err != nil {
			return err
		}
		applied = &a
	}
	fold := func(held *registrar.Restrictions) (bool, error) {
		if err := m.RemoveCovered(held); err != nil {
			return false, err
		}
		if applied != nil {
			if code := held.Merge(*applied); code != registrar.CodeOK {
				return false, (registrar.Result{Code: code}).Err()
			}
		}
		if !m.CoversRetirements(*held) {
			return false, ErrEvidence
		}
		return true, nil
	}
	for {
		o, err := n.prepareOverlay(fold)
		if err != nil {
			return err
		}
		view := m.AppliedView()
		view.Shadow(o.held)
		if done, err := n.commitReplacement(m, prepared, o, view); done {
			return err
		}
	}
}

// commitReplacement reports false, writing nothing, when a local change
// landed after o was prepared.
func (n *Node) commitReplacement(m *registrar.Machine, prepared preparedRows, o overlay, view *registrar.Machine) (bool, error) {
	l := &n.local
	l.mu.Lock()
	defer l.mu.Unlock()
	if !n.current(o) {
		return false, nil
	}
	if err := n.writeReplacement(m, prepared, o.body); err != nil {
		return true, err
	}
	l.held, l.view = o.held, view
	l.version++
	return true, nil
}

func (n *Node) writeReplacement(m *registrar.Machine, prepared preparedRows, body []byte) error {
	err := n.cfg.Store.Update(context.Background(), func(tx registrar.Tx) error {
		if err := tx.Drop(registrar.Collection); err != nil {
			return err
		}
		for key, b := range prepared {
			if err := tx.Put(registrar.Collection, key, b); err != nil {
				return err
			}
		}
		if body != nil {
			if err := putHeld(tx, n.cfg.Network, body); err != nil {
				return err
			}
		}
		return n.putAuthority(tx, m, nil, false)
	})
	if err != nil {
		n.failed = err
	}
	return err
}
