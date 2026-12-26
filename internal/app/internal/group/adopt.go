package group

import (
	"context"
	"encoding/json"
	"slices"
	"time"

	"github.com/openvandra/vandra/internal/app/internal/consensus"
	"github.com/openvandra/vandra/internal/app/internal/registrar"
)

type ancestor struct {
	Epoch    consensus.Epoch
	Creation [32]byte
	Base     uint64
}

type adoption struct {
	Checkpoint [32]byte
	Reviewer   string
	Manual     bool
	Removed    bool
	Pending    *decision
	Network    string
	Plan       [32]byte
	Epoch      consensus.Epoch
	Raft       uint64
	Nonce      string
}

func (n *Node) ancestry() []ancestor {
	if n.repair.installed == nil {
		return []ancestor{{Epoch: n.m.Epoch, Creation: digest([]any{n.cfg.Network, n.m.Epoch})}}
	}
	p := n.repair.installed.Plan
	line := slices.Clone(p.Lineage)
	line = append(line, ancestor{Epoch: p.Epoch, Creation: p.Digest(), Base: p.Base})
	return line[max(0, len(line)-64):]
}

func sharedHistory(local []ancestor, p RecoveryPlan) bool {
	if len(p.Lineage) == 0 || len(p.Lineage) > 64 || p.Lineage[len(p.Lineage)-1].Epoch != p.Predecessor {
		return false
	}
	return intersects(local, p.Lineage)
}

func intersects(local, remote []ancestor) bool {
	common := false
	for i, a := range remote {
		if i > 0 && a.Epoch.N <= remote[i-1].Epoch.N {
			return false
		}
		for _, b := range local {
			if a.Epoch == b.Epoch {
				if a.Creation != b.Creation {
					return false
				}
				common = true
			}
		}
	}
	return common
}

func (p RecoveryPlan) eligible(id uint64) bool {
	var latest Survivor
	for _, s := range p.Survivors {
		if s.Epoch == p.Predecessor && (latest.Node == 0 || s.Conf > latest.Conf) {
			latest = s
		}
	}
	return !slices.ContainsFunc(p.Members, func(m consensus.Member) bool { return m.ID == id }) && slices.ContainsFunc(latest.Members, func(m consensus.Member) bool {
		return m.ID == id && (m.Role == consensus.Voter || m.Role == consensus.Learner)
	})
}

// admit runs on the winner. The learner must already appear under its
// own new id in an applied snapshot before it can fetch any document.
func (n *Node) admit(from uint64, q request) (reply, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.failed != nil {
		return reply{}, ErrChanged
	}
	if err := n.reconcileInvitations(); err != nil {
		n.fail(err)
		return reply{}, err
	}
	d := n.repair.installed
	if d == nil || n.failed != nil || !n.member() || n.local.provisional || d.Plan.Digest() != q.Reservation.Plan || !slices.Contains(n.cfg.Peers(), from) {
		return reply{}, ErrEvidence
	}
	if q.Kind == "attest" {
		status := n.cons.Status()
		ref := n.cons.Snapshot()
		members := n.cons.Members()
		if status.Joint || status.Leader == 0 || !votingIdentity(members, n.cfg.Self, status.Raft) || ref.Index > n.m.Applied || ref.Index < status.Conf || !sameMembership(members, ref.Members) {
			return reply{}, ErrEvidence
		}
		return reply{Plan: d.Plan.Digest(), Raft: status.Raft, Ref: &ref, Source: Survivor{Node: n.cfg.Self, Epoch: n.m.Epoch, Conf: status.Conf, Members: members}}, nil
	}
	invite, known := n.m.Invitation(from)
	if !known || invite.Removed != (registrar.Revision{}) || invite.Raft != 0 && invite.Raft != q.Reservation.Raft || !consensus.ValidRaftID(q.Reservation.Raft) {
		return reply{}, ErrEvidence
	}
	if !n.ready() && n.cons.Status().Leader != 0 {
		return reply{Leader: n.cons.Status().Leader, Plan: d.Plan.Digest()}, nil
	}
	if !n.ready() {
		return reply{}, ErrEvidence
	}
	for _, m := range n.cons.Members() {
		if m.ID != from {
			continue
		}
		if m.Raft != q.Reservation.Raft || m.Role != consensus.Learner {
			return reply{}, ErrChanged
		}
		ref := n.cons.Snapshot()
		if !slices.Contains(ref.Members, m) {
			return reply{}, ErrChanged
		}
		return reply{Ref: &ref, Plan: d.Plan.Digest()}, nil
	}
	_, err := n.changeMembers(consensus.Change{Node: from, Raft: q.Reservation.Raft, Role: consensus.Learner})
	return reply{}, err
}

// Only authenticated respondents contribute trust, never names supplied
// by another voter in a snapshot reference.
type voteTally struct {
	responded map[uint64]bool
	anchored  bool
}

func (t *voteTally) observe(id uint64, members []consensus.Member, anchor bool) bool {
	votes := 0
	voter := false
	for _, m := range members {
		if m.Role.Votes() {
			votes++
			voter = voter || m.ID == id
		}
	}
	if !voter {
		return false
	}
	if t.responded == nil {
		t.responded = map[uint64]bool{}
	}
	t.responded[id] = true
	t.anchored = t.anchored || anchor
	return t.anchored && len(t.responded)*2 > votes
}

func (n *Node) promotedCreator(p RecoveryPlan) bool {
	if !sharedHistory(n.ancestry(), p) {
		return false
	}
	for _, m := range n.cons.Members() {
		if m.ID != p.Epoch.Node || m.Role != consensus.Learner {
			continue
		}
		// The learner may have remained a learner across several new
		// epochs. Require our exact ancestor, the creator's predecessor
		// membership and (in offerAdoption) its authenticated current vote.
		if p.Predecessor != n.m.Epoch && !slices.ContainsFunc(p.Lineage, func(a ancestor) bool { return a.Epoch == n.m.Epoch }) {
			return false
		}
		for _, s := range p.Survivors {
			if s.Epoch != p.Predecessor {
				continue
			}
			if p.Predecessor == n.m.Epoch {
				if slices.Contains(s.Members, m) {
					return true
				}
				continue
			}
			if slices.ContainsFunc(s.Members, func(prev consensus.Member) bool {
				return prev.ID == m.ID && (prev.Role == consensus.Learner || prev.Role == consensus.Voter)
			}) {
				return true
			}
		}
	}
	return false
}

func (n *Node) offerAdoption(from uint64, d decision) {
	if n.cfg.Witness || n.cfg.Exchange == nil || n.cfg.Peers == nil {
		return
	}
	// Read before the roster, so no proof outlives a change of it.
	roster := n.cfg.RosterVersion()
	// Only local, durable membership facts can establish a trust anchor.
	anchors := map[uint64]bool{}
	peers := slices.Clone(n.cfg.Peers())
	if len(peers) > maxPeers {
		return
	}
	for _, id := range peers {
		if n.m.PredecessorVoter(id) || slices.ContainsFunc(n.cons.Members(), func(m consensus.Member) bool { return m.ID == id && m.Role == consensus.Voter }) {
			anchors[id] = true
		}
	}
	promoted := n.promotedCreator(d.Plan)
	pending := n.repair.fence
	if pending != nil && pending.Plan != d.Plan.Digest() {
		pending = nil
	}
	if len(anchors) == 0 && !promoted && pending == nil {
		return
	}
	n.repair.busy = true
	run := n.incarnation
	n.cfg.Go(func() {
		defer n.releaseRound()
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		p := d.Plan
		h := p.Digest()
		q := request{Kind: "attest", Nonce: newIncarnation(), Reservation: reservation{Plan: h}}
		counts := map[[32]byte]voteTally{}
		seen := map[uint64]bool{}
		for _, id := range append([]uint64{p.Epoch.Node, from}, peers...) {
			if id == n.cfg.Self || seen[id] || !slices.Contains(peers, id) {
				continue
			}
			seen[id] = true
			short, stop := context.WithTimeout(ctx, 2*time.Second)
			answer, err := n.call(short, id, q)
			stop()
			if err != nil || !validAttestation(p, id, answer) {
				continue
			}
			ref := answer.Ref
			key := digest([]any{h, ref, answer.Source.Conf})
			tally := counts[key]
			majority := tally.observe(id, ref.Members, anchors[id])
			counts[key] = tally
			if id == p.Epoch.Node && (anchors[id] || promoted) || majority && len(tally.responded) >= 2 {
				if n.adoptVerified(ctx, id, d, run, roster) {
					return
				}
				break
			}
		}
		// Snapshot-only voters can prove removal without a creation
		// decision, and a held identity's removal needs no readmission
		// scan. Give that query its own window after attestation.
		if pending != nil && !pending.Removed && !pending.Manual {
			n.checkPendingRemoval(context.Background(), pending, pending.Raft)
		}
	})
}
func votingIdentity(ms []consensus.Member, id, raft uint64) bool {
	return slices.ContainsFunc(ms, func(m consensus.Member) bool { return m.ID == id && m.Raft == raft && m.Role.Votes() })
}
func sameMembership(a, b []consensus.Member) bool {
	if len(a) != len(b) || len(a) > maxPeers {
		return false
	}
	for _, m := range a {
		if !slices.Contains(b, m) {
			return false
		}
	}
	return true
}
func validAttestation(p RecoveryPlan, id uint64, r reply) bool {
	ref := r.Ref
	return ref != nil && r.Plan == p.Digest() && r.Source.Node == id && r.Source.Epoch == p.Epoch && ref.Epoch == p.Epoch && ref.Term > 0 && ref.Index >= max(1, p.Base, r.Source.Conf) && ref.Digest != [32]byte{} && len(ref.Members) <= maxPeers && Validate(ref.Members) == nil && sameMembership(r.Source.Members, ref.Members) && votingIdentity(ref.Members, id, r.Raft)
}

// fenceWrite bounds the write of one local row, such as a fence, whatever is
// left of its round.
const fenceWrite = 10 * time.Second

// outlasting is a context for a write that the end of ctx must not leave
// with an unknown outcome.
func outlasting(ctx context.Context, limit time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), limit)
}

// ended is why ctx is over, nil while it is not. Err alone says so only once
// a timer of the context's own has run, which can be after its deadline; what
// cannot be taken back asks the clock too.
func ended(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if t, ok := ctx.Deadline(); ok && !time.Now().Before(t) {
		return context.DeadlineExceeded
	}
	return nil
}

// fenceFor fences this Node for d, whose proof was gathered under roster.
func (n *Node) fenceFor(ctx context.Context, d decision, run string, roster uint64) (*adoption, error) {
	p := d.Plan
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.incarnation != run || n.m == nil || !n.m.Epoch.Less(p.Epoch) {
		return nil, ErrChanged
	}
	if old := n.repair.fence; old != nil {
		if old.Plan == p.Digest() {
			return old, nil
		}
		if !old.Epoch.Less(p.Epoch) {
			return nil, ErrChanged
		}
	}
	id, err := consensus.NewRaftID()
	if err != nil {
		return nil, err
	}
	pending := decision{Plan: p, Signature: d.Signature}
	a := &adoption{Pending: &pending, Manual: !sharedHistory(n.ancestry(), p), Network: n.cfg.Network, Plan: p.Digest(), Epoch: p.Epoch, Raft: id, Nonce: newIncarnation()}
	b, err := json.Marshal(a)
	if err != nil || len(b) > 256<<10 {
		return nil, ErrEvidence
	}
	n.local.mu.Lock()
	defer n.local.mu.Unlock()
	if n.cfg.RosterVersion() != roster {
		return nil, ErrChanged
	}
	if err = ended(ctx); err != nil {
		return nil, err
	}
	write, stop := outlasting(ctx, fenceWrite)
	defer stop()
	n.local.provisional = true
	if err = n.cfg.Store.Update(write, func(tx registrar.Tx) error { return tx.Put(LocalCollection, "adoption", b) }); err != nil {
		n.local.uncertain = true
		return nil, err
	}
	n.repair.fence = a
	return a, nil
}

// adoptVerified reports whether it asked for readmission. Before that, a
// held identity's removal is still undiscovered and the caller checks it.
func (n *Node) adoptVerified(ctx context.Context, from uint64, d decision, run string, roster uint64) bool {
	a, err := n.fenceFor(ctx, d, run, roster)
	if err != nil {
		return false
	}
	old, err := n.capture(ctx, n.cfg.Self, newIncarnation(), "")
	if err != nil || old.cut.Roster != roster {
		return false
	}
	if old.auditFork(d.Plan) != nil {
		return false
	}
	held, err := registrar.DecodeRestrictions(old.held)
	if err != nil {
		return false
	}
	if old.cut, err = n.installOverlay(old.cut, held); err != nil {
		return false
	}
	if a.Manual || a.Removed {
		return true
	}
	q := request{Nonce: a.Nonce, Kind: "add", Reservation: reservation{Plan: a.Plan, Raft: a.Raft}}
	res, err := n.call(ctx, from, q)
	if err == nil && res.Plan == a.Plan && res.Leader != 0 && res.Leader != from && slices.Contains(n.cfg.Peers(), res.Leader) {
		from = res.Leader
		res, err = n.call(ctx, from, q)
	}
	if err != nil || res.Ref == nil || res.Plan != a.Plan {
		n.checkPendingRemoval(ctx, a, a.Raft)
		return true
	}
	image, err := n.cfg.Transport.Fetch(ctx, from, res.Ref.Digest)
	if err != nil || len(image) > 16<<20 {
		return true
	}
	winner, err := registrar.DecodeMachine(image)
	if err != nil {
		return true
	}
	var history registrar.History
	if json.Unmarshal(old.history, &history) != nil || winner.History().Compare(history, n.cfg.Self, &held) != nil {
		return true
	}
	if old.cut, err = n.installOverlay(old.cut, held); err != nil {
		return true
	}
	d.Removed = false
	d.Completed = 0
	d.Joined = nil
	d.Excluded = nil
	d.Added = res.Ref
	d.Left = nil
	d.Ready = false
	if n.stage(ctx, d, image, old.cut, old.audit, nil) == nil {
		n.cfg.Transport.Send(from, envelope(kindInstalled, a.Plan[:]))
	}
	return true
}
