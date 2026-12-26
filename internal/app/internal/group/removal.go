package group

import (
	"context"
	"encoding/json"
	"slices"
	"sync"
	"time"

	"github.com/openvandra/vandra/internal/app/internal/consensus"
	"github.com/openvandra/vandra/internal/app/internal/registrar"
)

// Status discloses no document. Only a read against the current quorum
// can retire an identity which still has a valid creation seal.
func (n *Node) removalStatus(ctx context.Context, from uint64, q request) (reply, error) {
	n.mu.Lock()
	d := n.repair.installed
	s := n.cons.Status()
	if n.m == nil {
		n.mu.Unlock()
		return reply{}, ErrEvidence
	}
	invite, known := n.m.Invitation(from)
	eligible := known && invite.Removed != (registrar.Revision{}) && invite.Raft == q.Reservation.Raft && n.m.RecoveryMatches(q.Reservation.Plan) && votingIdentity(n.cons.Members(), n.cfg.Self, s.Raft) && !n.local.provisional && !s.Joint && n.member()
	n.mu.Unlock()
	if !eligible {
		return reply{}, ErrEvidence
	}
	if _, err := n.GetLinear(ctx, "recovery"); err != nil {
		return reply{}, err
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	now := n.cons.Status()
	if n.repair.installed != d || n.local.provisional || now.Epoch != s.Epoch || now.Term != s.Term || now.Conf != s.Conf || now.Joint || !n.member() {
		return reply{}, ErrChanged
	}
	return reply{Plan: q.Reservation.Plan, Raft: q.Reservation.Raft, Source: Survivor{Epoch: s.Epoch, Conf: s.Conf, Members: n.cons.Members()}}, nil
}

// A snapshot-only voter knows the replicated preimage digest even when
// it never received the original signed installation decision. The proof
// holds only under the roster version it returns, read before the roster.
func (n *Node) removalQuorum(ctx context.Context, p RecoveryPlan, raft uint64, known []consensus.Member) (roster uint64, removed bool) {
	if n.cfg.Peers == nil {
		return 0, false
	}
	roster = n.cfg.RosterVersion()
	peers := slices.Clone(n.cfg.Peers())
	if len(peers) > maxPeers {
		return roster, false
	}
	anchors := map[uint64]bool{}
	for _, set := range [][]consensus.Member{p.Members, known} {
		for _, m := range set {
			if m.Role.Votes() {
				anchors[m.ID] = true
			}
		}
	}
	p.Image = [32]byte{}
	q := request{Kind: "removed", Nonce: newIncarnation(), Reservation: reservation{Plan: p.Digest(), Raft: raft}}
	counts := map[[32]byte]voteTally{}
	// Leave a second of the discovery window for scheduling and persistence.
	const workers = 32
	deadline := time.Now().Add(4 * time.Second)
	slots := make(chan int, len(peers))
	answers := make([]reply, len(peers))
	for i, id := range peers {
		if id != n.cfg.Self {
			slots <- i
		}
	}
	close(slots)
	var wg sync.WaitGroup
	for range min(workers, len(peers)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range slots {
				if ctx.Err() != nil {
					return
				}
				// Redistribute time saved by fast replies. Even a full
				// roster of silent peers leaves about 500 ms per wave.
				waves := 1 + len(slots)/workers
				timeout := min(time.Second, time.Until(deadline)/time.Duration(waves))
				short, stop := context.WithTimeout(ctx, timeout)
				r, err := n.call(short, peers[i], q)
				stop()
				if err == nil {
					answers[i] = r
				}
			}
		}()
	}
	wg.Wait()
	for i, id := range peers {
		r := answers[i]
		if r.Plan != q.Reservation.Plan || r.Raft != raft || r.Source.Epoch != p.Epoch || len(r.Source.Members) > maxPeers || Validate(r.Source.Members) != nil || slices.ContainsFunc(r.Source.Members, func(m consensus.Member) bool { return m.Raft == raft }) {
			continue
		}
		key := digest(r.Source)
		tally := counts[key]
		if tally.observe(id, r.Source.Members, anchors[id]) {
			return roster, true
		}
		counts[key] = tally
	}
	return roster, false
}

func (n *Node) checkRemoval(d *decision) {
	if n.repair.checking || n.repair.busy || n.cfg.Exchange == nil {
		return
	}
	run := n.incarnation
	raft := n.cons.Status().Raft
	members := slices.Clone(n.cons.Members())
	n.repair.checking = true
	n.cfg.Go(func() {
		defer func() { n.mu.Lock(); n.repair.checking = false; n.mu.Unlock() }()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		roster, removed := n.removalQuorum(ctx, d.Plan, raft, members)
		if !removed {
			return
		}
		next := *d
		next.Removed = true
		next.Left = nil
		n.mu.Lock()
		defer n.mu.Unlock()
		n.local.mu.Lock()
		if n.incarnation != run || n.repair.installed != d || !n.local.provisional || n.repair.fence != nil || n.cfg.RosterVersion() != roster || ended(ctx) != nil {
			n.local.mu.Unlock()
			return
		}
		write, stop := outlasting(ctx, fenceWrite)
		err := n.persistDecision(write, next)
		stop()
		n.local.mu.Unlock()
		if err != nil {
			n.fail(err)
			return
		}
		n.cons.Stop()
	})
}

func (n *Node) retired() bool { return n.repair.installed != nil && n.repair.installed.Removed }

// An excluded sealed voter may never obtain the bootstrap image. Quorum
// removal evidence retires that invitation while its old WAL stays pinned.
func (n *Node) checkPendingRemoval(parent context.Context, a *adoption, raft uint64) {
	ctx, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()
	roster, removed := n.removalQuorum(ctx, a.Pending.Plan, raft, nil)
	if !removed {
		return
	}
	next := *a
	next.Removed = true
	b, err := json.Marshal(next)
	if err != nil {
		return
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	n.local.mu.Lock()
	if n.repair.fence != a || n.cfg.RosterVersion() != roster || ended(ctx) != nil {
		n.local.mu.Unlock()
		return
	}
	write, stop := outlasting(ctx, fenceWrite)
	err = n.cfg.Store.Update(write, func(tx registrar.Tx) error { return tx.Put(LocalCollection, "adoption", b) })
	stop()
	n.local.mu.Unlock()
	if err != nil {
		n.fail(err)
		return
	}
	n.repair.fence = &next
}
