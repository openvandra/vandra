package group

import (
	"bytes"
	"context"
	"encoding/json"
	"maps"
	"slices"
	"time"

	"github.com/openvandra/vandra/internal/app/internal/consensus"
	"github.com/openvandra/vandra/internal/app/internal/registrar"
)

func (n *Node) persistDecision(ctx context.Context, d decision) error {
	b, err := json.Marshal(d)
	if err != nil || len(b) > 256<<10 {
		return registrar.ErrFull
	}
	if err = n.cfg.Store.Update(ctx, func(tx registrar.Tx) error { return tx.Put(LocalCollection, "transition", b) }); err != nil {
		return err
	}
	n.repair.installed = &d
	return nil
}

func (n *Node) receipt(from uint64, b []byte) {
	d := n.repair.installed
	if d == nil || !slices.Contains(d.Left, from) {
		return
	}
	h := d.Plan.Digest()
	if !bytes.Equal(h[:], b) {
		return
	}
	copy := *d
	copy.Left = slices.DeleteFunc(slices.Clone(d.Left), func(id uint64) bool { return id == from })
	if err := n.persistDecision(context.Background(), copy); err != nil {
		n.fail(err)
	}
}

func (n *Node) heal() {
	if n.failed != nil || n.m == nil || n.cfg.LoadLocal == nil {
		return
	}
	n.retryAbort()
	if err := n.reconcileInvitations(); err != nil {
		n.fail(err)
		return
	}
	if n.local.provisional && n.repair.fence == nil {
		n.checkBarrier()
	}
	if n.failed != nil {
		return
	}
	d := n.repair.installed
	if d != nil && n.local.provisional && n.ticks%(10*gossipEvery) == 0 {
		n.checkRemoval(d)
	}
	if d == nil || len(d.Left) == 0 {
		return
	}
	to := d.Left[n.repair.contact%len(d.Left)]
	n.repair.contact = (n.repair.contact + 1) % len(d.Left)
	if d.Excluded[to] {
		return
	}
	if !slices.ContainsFunc(n.cons.Members(), func(m consensus.Member) bool { return m.ID == to }) && (!n.ready() || n.local.provisional) {
		return
	}
	b, err := json.Marshal(d)
	if err == nil && len(b) <= consensus.MaxMessageSize {
		n.cfg.Transport.Send(to, envelope(kindBootstrap, b))
	}
}

// A learner added only on the losing branch keeps gossiping to its old
// peers. A returning peer can relay the decision, but cannot attest to it.
func (n *Node) relayToLosingMember(from uint64, epoch consensus.Epoch) {
	d := n.repair.installed
	if d == nil || epoch.N == 0 || !epoch.Less(d.Plan.Epoch) || d.Excluded[from] || n.cfg.Peers == nil || !slices.Contains(n.cfg.Peers(), from) {
		return
	}
	if d.Plan.eligible(from) || slices.ContainsFunc(d.Plan.Members, func(m consensus.Member) bool { return m.ID == from }) {
		return
	}
	b, err := json.Marshal(decision{Plan: d.Plan, Signature: d.Signature})
	if err == nil && len(b) <= 256<<10 {
		n.cfg.Transport.Send(from, envelope(kindBootstrap, b))
	}
}

func (n *Node) bootstrap(from uint64, b []byte) {
	var d decision
	if n.m == nil || n.cfg.LoadLocal == nil || n.cfg.Peers == nil {
		return
	}
	// Read before the roster, so the fence is not written over a change.
	roster := n.cfg.RosterVersion()
	if !slices.Contains(n.cfg.Peers(), from) || n.repair.busy || len(b) > 256<<10 || json.Unmarshal(b, &d) != nil || !d.verify(n.cfg.Network) {
		return
	}
	p := d.Plan
	h := p.Digest()
	if !slices.ContainsFunc(p.Members, func(m consensus.Member) bool { return m.ID == from }) {
		if n.m.Epoch.Less(p.Epoch) && !p.eligible(n.cfg.Self) && slices.ContainsFunc(n.cons.Members(), func(m consensus.Member) bool { return m.ID == from }) {
			n.offerAdoption(from, d)
		}
		return
	}
	if n.m.Epoch == p.Epoch && n.repair.installed != nil && n.repair.installed.Plan.Digest() == h {
		n.cfg.Transport.Send(from, envelope(kindInstalled, h[:]))
		return
	}
	r := n.repair.reservations[p.Epoch.Node]
	if n.m.Epoch.Less(p.Epoch) && r.Plan != h {
		n.offerAdoption(from, d)
		return
	}
	if r.Aborted || !n.m.Epoch.Less(p.Epoch) || r.Plan != h || !bytes.Equal(r.Key, p.Public) {
		return
	}
	if a := n.repair.fence; a != nil && (a.Removed || a.Manual || p.Epoch.Less(a.Epoch)) {
		return
	}
	run := n.incarnation
	n.repair.busy = true
	d.Removed = false
	d.Completed = 0
	d.Joined = nil
	d.Excluded = nil
	d.Added = nil
	d.Ready = false
	n.cfg.Go(func() {
		defer n.releaseRound()
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		a, err := n.fenceFor(ctx, d, run, roster)
		if err != nil || a.Manual || a.Removed {
			return
		}
		image, err := n.cfg.Transport.Fetch(ctx, from, p.Image)
		if err != nil || len(image) > 16<<20 {
			n.checkPendingRemoval(ctx, a, r.Raft)
			return
		}
		// The download may outlast an unrelated change of the roster. What
		// follows needs only that the sender is still in it.
		roster := n.cfg.RosterVersion()
		d.Left = slices.Clone(n.cfg.Peers())
		if !slices.Contains(d.Left, from) {
			return
		}
		old, err := n.capture(ctx, n.cfg.Self, newIncarnation(), "")
		if err != nil || old.cut.Roster != roster {
			return
		}
		if err = old.auditFork(p); err != nil {
			return
		}
		overlay, err := registrar.DecodeRestrictions(old.held)
		if err != nil {
			return
		}
		winner, err := registrar.DecodeMachine(image)
		var history registrar.History
		if err != nil || json.Unmarshal(old.history, &history) != nil || winner.History().Compare(history, n.cfg.Self, &overlay) != nil {
			return
		}
		if old.cut, err = n.installOverlay(old.cut, overlay); err != nil {
			return
		}
		if err = n.stage(ctx, d, image, old.cut, old.audit, nil); err == nil {
			n.cfg.Transport.Send(from, envelope(kindInstalled, h[:]))
		}
	})
}

// installOverlay saves h, derived from the held overlay of token's cut, and
// returns that cut advanced to the held version it leaves. Narrowing may land
// after the capture: held overlays only grow by it, so their union keeps
// both, while any other change of the cut, or an ambiguous local write,
// aborts. The cut keeps the roster version it was captured under, so a roster
// that changes during the install is refused by the stage that follows. The
// union, its encoding and the shadowed view are prepared off the local gate.
func (n *Node) installOverlay(token cut, h registrar.Restrictions) (cut, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	l := &n.local
	// Called under the local gate. Evidence cannot be complete while local
	// state is closed.
	settled := func() bool {
		now := n.cutLocked()
		now.Held = token.Held
		return now == token && !l.closed()
	}
	l.mu.Lock()
	ok := settled()
	l.mu.Unlock()
	if !ok {
		return token, ErrChanged
	}
	prepare := func(o *overlay) error {
		if o.pending != nil {
			return ErrChanged
		}
		if code := o.held.Merge(h); code != registrar.CodeOK {
			return (registrar.Result{Code: code}).Err()
		}
		if err := o.encode(n.cfg.Network); err != nil {
			return err
		}
		o.view = n.m.AppliedView()
		o.view.Shadow(o.held)
		return nil
	}
	next := token
	err := n.replaceOverlay(prepare, func(o overlay) error {
		if !settled() {
			return ErrChanged
		}
		if err := n.saveHeld(o.rows.put); err != nil {
			return err
		}
		l.held = o.held
		if l.view != nil {
			l.view = o.view
		}
		l.version++
		next.Held = l.version
		return nil
	})
	return next, err
}

// Record each admitted identity before it can fetch. A later removal or
// replacement permanently ends this decision's automatic invitation.
func (n *Node) reconcileInvitations() error {
	d := n.repair.installed
	if d == nil || n.cons.Status().Joint {
		return nil
	}
	current := map[uint64]uint64{}
	for _, m := range n.cons.Members() {
		current[m.ID] = m.Raft
	}
	next := *d
	next.Joined = maps.Clone(d.Joined)
	if next.Joined == nil {
		next.Joined = map[uint64]uint64{}
	}
	next.Excluded = maps.Clone(d.Excluded)
	if next.Excluded == nil {
		next.Excluded = map[uint64]bool{}
	}
	for _, m := range d.Plan.Members {
		next.Joined[m.ID] = m.Raft
	}
	for id, raft := range current {
		if invite, ok := n.m.Invitation(id); ok && invite.Raft == raft && next.Joined[id] == 0 {
			next.Joined[id] = raft
		}
	}
	for _, id := range d.Left {
		if invite, ok := n.m.Invitation(id); ok && invite.Removed != (registrar.Revision{}) {
			next.Excluded[id] = true
		}
	}
	for id, raft := range next.Joined {
		if current[id] != raft {
			next.Excluded[id] = true
		}
	}
	next.Left = slices.DeleteFunc(slices.Clone(d.Left), func(id uint64) bool { return next.Excluded[id] })
	if n.cfg.Peers != nil {
		for _, id := range n.cfg.Peers() {
			invite, ok := n.m.Invitation(id)
			if ok && invite.Raft == 0 && invite.Removed == (registrar.Revision{}) && id != n.cfg.Self && !slices.Contains(next.Left, id) && len(next.Left) < maxPeers {
				next.Left = append(next.Left, id)
			}
		}
	}
	if maps.Equal(d.Joined, next.Joined) && maps.Equal(d.Excluded, next.Excluded) && slices.Equal(next.Left, d.Left) {
		return nil
	}
	return n.persistDecision(context.Background(), next)
}

// The barrier is an ordinary bounded pending read. A term or configuration
// change while it was in flight requires a new quorum observation.
func (n *Node) checkBarrier() {
	s := n.cons.Status()
	if s.Leader == 0 || s.Joint || n.repair.installed != nil && s.Term <= 1 {
		return
	}
	if n.repair.barrier == nil {
		r, err := n.startReadLocked("recovery")
		if err != nil {
			return
		}
		n.repair.barrier = r
		n.repair.barrierConf = s.Conf
	}
	r := n.repair.barrier
	select {
	case <-r.done:
		n.repair.barrier = nil
	default:
		return
	}
	if r.err != nil || r.epoch != s.Epoch || r.term != s.Term || s.Conf != n.repair.barrierConf || !slices.ContainsFunc(n.cons.Members(), func(m consensus.Member) bool { return m.ID == n.cfg.Self && m.Raft == s.Raft }) {
		return
	}
	if d := n.repair.installed; d != nil && !d.Ready {
		next := *d
		next.Ready = true
		next.Completed = time.Now().UnixMilli()
		if err := n.persistDecision(context.Background(), next); err != nil {
			n.fail(err)
			return
		}
	}
	n.local.mu.Lock()
	n.local.conf = s.Conf
	n.local.provisional = false
	n.local.mu.Unlock()
}
