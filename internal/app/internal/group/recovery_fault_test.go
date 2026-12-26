package group

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app/internal/consensus"
	"github.com/openvandra/vandra/internal/app/internal/registrar"
)

type stalledTail struct {
	consensus.Plugin
	tailSource
	entered, release chan struct{}
}

func (s stalledTail) PinTail() (uint64, func(uint64, int) ([]consensus.Entry, uint64, error)) {
	v, scan := s.tailSource.PinTail()
	return v, func(from uint64, limit int) ([]consensus.Entry, uint64, error) {
		close(s.entered)
		<-s.release
		return scan(from, limit)
	}
}

func TestRecoveryHeldDriftDuringScan(t *testing.T) {
	w := newNet(t, nodeA)
	w.form(voter(nodeA))
	n := w.nodes[nodeA]
	n.cfg.LoadLocal = n.cfg.Store.(*memStore).LoadLocal
	n.cfg.Peers = func() []uint64 { return nil }
	n.cfg.Exchange = func(context.Context, uint64, []byte) ([]byte, error) { return nil, ErrEvidence }
	r := n.m.Apply(n.m.Applied+1, registrar.Proposal{Principal: "owner", Op: "install", Command: registrar.Command{Kind: registrar.KindInstance, Instance: "x", Generation: "g", Key: "instance/x", Value: []byte(`{"id":"x","generation":"g"}`)}})
	if r.Err() != nil {
		t.Fatal(r)
	}
	n.publishApplied()
	stalled := stalledTail{n.cons, n.cons.(tailSource), make(chan struct{}), make(chan struct{})}
	n.cons = stalled
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	result := make(chan error, 1)
	req := RecoveryRequest{Principal: "owner", Op: "one", Force: true}
	go func() { _, err := n.PreviewRecovery(ctx, req); result <- err }()
	select {
	case <-stalled.entered:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if _, err := n.PreviewRecovery(ctx, req); !errors.Is(err, consensus.ErrBusy) {
		t.Fatal(err)
	}
	narrow := make(chan error, 1)
	go func() {
		_, err := n.Take(registrar.Restriction{Instance: "x", Generation: "g", Origin: "node", Effect: "disable"}, r.Revision)
		narrow <- err
	}()
	select {
	case err := <-narrow:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		close(stalled.release)
		t.Fatal(ctx.Err())
	}
	close(stalled.release)
	if err := <-result; err == nil || n.repair.preview != nil || !n.Restricted("x", "g", "", nil) {
		t.Fatal(err)
	}
}

func sealedGroup(t *testing.T) (*net, chan func(), decision) {
	t.Helper()
	w := newNet(t, nodeA, nodeB, laptop)
	w.form(voter(nodeA), voter(nodeB), voter(laptop))
	jobs := make(chan func(), 32)
	for id, n := range w.nodes {
		n.cfg.LoadLocal = n.cfg.Store.(*memStore).LoadLocal
		n.cfg.Go = func(f func()) { jobs <- f }
		n.cfg.Peers = func() []uint64 {
			return slices.DeleteFunc(slices.Clone(w.ids), func(other uint64) bool { return other == id })
		}
		n.cfg.Exchange = func(ctx context.Context, to uint64, b []byte) ([]byte, error) {
			return w.nodes[to].RecoveryQuery(ctx, id, b)
		}
		n.publishApplied()
		w.cfgs[id] = n.cfg
	}
	n := w.nodes[nodeA]
	ctx := context.Background()
	p, err := n.PreviewRecovery(ctx, RecoveryRequest{Principal: "owner", Op: "relay", Force: true})
	if err != nil {
		t.Fatal(err)
	}
	c, err := n.round(ctx, p)
	if err != nil || c.plan.Digest() != p.Digest() {
		t.Fatal(err)
	}
	if err = c.reserveMembers(ctx, n, "seal"); err != nil {
		t.Fatal(err)
	}
	h := p.Digest()
	d := decision{Plan: p, Signature: ed25519.Sign(n.repair.key, h[:]), Left: n.cfg.Peers()}
	if err = n.stage(ctx, d, c.image, c.cut, c.audit, nil); err != nil {
		t.Fatal(err)
	}
	return w, jobs, d
}

func TestRecoveryRelayWithoutCreator(t *testing.T) {
	w, jobs, d := sealedGroup(t)
	p := d.Plan
	b, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	w.nodes[nodeB].Recv(nodeA, envelope(kindBootstrap, b))
	if len(jobs) != 1 {
		t.Fatal("missing bootstrap")
	}
	(<-jobs)()
	if w.nodes[nodeB].m.Epoch != p.Epoch {
		t.Fatal("relay did not install")
	}
	w.crash(nodeA)
	for range 300 {
		w.step()
		for len(jobs) > 0 && w.nodes[laptop].m.Epoch != p.Epoch {
			(<-jobs)()
		}
		if w.nodes[laptop].m.Epoch == p.Epoch && w.ready() != nil && !w.nodes[nodeB].local.provisional && !w.nodes[laptop].local.provisional {
			return
		}
	}
	t.Fatal(w.nodes[nodeB].Status(), w.nodes[laptop].Status())
}

func TestIsolationDeltasAcrossCompaction(t *testing.T) {
	w := newNet(t, nodeA)
	w.form(voter(nodeA))
	n := w.leader()
	expected := registrar.Isolation{Origins: map[string]registrar.Restriction{}, Evidence: registrar.Evidence{Overflow: true, Ended: []string{"1", "2", "3", "4", "5", "6", "7"}}}
	for i := range registrar.MaxOrigins {
		id := fmt.Sprintf("origin-%03d", i)
		record := registrar.Restriction{Instance: "x", Generation: "g", Origin: id, Effect: "isolate", Hi: 1, By: "person", Op: id}
		expected.Origins[id] = record
	}
	for i := range registrar.MaxOrigins {
		r := expected.Origins[fmt.Sprintf("origin-%03d", i)]
		b, err := json.Marshal(registrar.Delta{Record: &r, Evidence: expected.Evidence})
		if err != nil {
			t.Fatal(err)
		}
		c := registrar.Command{Kind: registrar.KindRestrict, Key: "instance/x", Instance: "x", Generation: "g", Value: b}
		if len(c.Value)+len(c.Key) > registrar.MaxEntry || len((registrar.Proposal{Command: c}).Encode()) > consensus.MaxEntrySize {
			t.Fatal("oversize delta")
		}
		if _, err = w.write(nodeA, c); err != nil {
			t.Fatal(err)
		}
		if i == 0 || i == 127 || i == 255 {
			s := n.m.Restrictions()
			if !s.Blocked("x", "g") || s.Cells["x/g"].Dominates(expected) != (i == 255) {
				t.Fatal(i)
			}
		}
		if i == 127 {
			n.cfg.SnapEvery = 1
			n.maybeSnapshot()
			w.crash(nodeA)
			w.restart(nodeA)
			n = w.leader()
			if _, err = w.write(nodeA, c); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// A partition with one surviving regular member commits its decision and
// retains the other side in Left before contact resumes.
func recoverSide(t *testing.T, w *net, id, other uint64, jobs chan func(), jump bool) decision {
	t.Helper()
	return recoverWithPeers(t, w, id, other, jobs, jump, nil)
}
func recoverWithPeers(t *testing.T, w *net, id, other uint64, jobs chan func(), jump bool, peers []uint64) decision {
	t.Helper()
	n := w.nodes[id]
	n.cfg.Go = func(f func()) { jobs <- f }
	n.cfg.LoadLocal = n.cfg.Store.(*memStore).LoadLocal
	n.cfg.Peers = func() []uint64 { return peers }
	n.cfg.Exchange = func(ctx context.Context, to uint64, b []byte) ([]byte, error) {
		return w.nodes[to].RecoveryQuery(ctx, id, b)
	}
	n.publishApplied()
	req := RecoveryRequest{Principal: "person", Op: nextOp(), Force: true}
	ctx := context.Background()
	if jump {
		if _, err := n.PreviewRecovery(ctx, req); err != nil {
			t.Fatal(err)
		}
	}
	p, err := n.PreviewRecovery(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	c, err := n.round(ctx, p)
	if err != nil || p.Digest() != c.plan.Digest() {
		t.Fatal("reprobe", err, p.Epoch, c.plan.Epoch)
	}
	if err = c.reserveMembers(ctx, n, "seal"); err != nil {
		t.Fatal(err)
	}
	h := p.Digest()
	d := decision{Plan: p, Signature: ed25519.Sign(n.repair.key, h[:]), Left: []uint64{other}}
	if err = n.stage(ctx, d, c.image, c.cut, c.audit, nil); err != nil {
		t.Fatal(err)
	}
	n.cfg.Peers = func() []uint64 { return []uint64{other} }
	cfg := w.cfgs[id]
	cfg.Go = n.cfg.Go
	cfg.LoadLocal = n.cfg.LoadLocal
	cfg.Peers = n.cfg.Peers
	cfg.Exchange = n.cfg.Exchange
	w.cfgs[id] = cfg
	return d
}

func TestSiblingAutomaticAdoption(t *testing.T) {
	for _, jump := range []bool{false, true} {
		t.Run(fmt.Sprintf("jump-%v", jump), func(t *testing.T) {
			w := threeMembers(t, false)
			w.crash(witness)
			w.partition(nodeA)
			jobs := make(chan func(), 32)
			left := recoverSide(t, w, nodeA, nodeB, jobs, false)
			right := recoverSide(t, w, nodeB, nodeA, jobs, jump)
			if !left.Plan.Epoch.Less(right.Plan.Epoch) || jump && right.Plan.Epoch.N <= 2 {
				t.Fatal(left.Plan.Epoch, right.Plan.Epoch)
			}
			w.run(8 * time.Second)
			w.heal()
			restarted := false
			for range 500 {
				w.step()
				for len(jobs) > 0 {
					(<-jobs)()
				}
				a := w.nodes[nodeA]
				if a.repair.fence != nil && !restarted {
					old := a.repair.fence.Raft
					w.crash(nodeA)
					w.restart(nodeA)
					if w.nodes[nodeA].repair.fence == nil || w.nodes[nodeA].repair.fence.Raft != old {
						t.Fatal("lost pinned join identity")
					}
					restarted = true
				}
				if restarted && a.m.Epoch == right.Plan.Epoch && !a.local.provisional && a.repair.fence == nil {
					return
				}
			}
			t.Fatal(w.nodes[nodeA].Status(), w.nodes[nodeB].Status(), w.nodes[nodeA].repair.fence)
		})
	}
}

func TestRecoverySupersedesOrphanSeals(t *testing.T) {
	w, jobs, d := sealedGroup(t)
	w.crash(nodeA)
	b := w.nodes[nodeB]
	b.cfg.Peers = func() []uint64 { return []uint64{laptop} }
	ctx := context.Background()
	p, err := b.PreviewRecovery(ctx, RecoveryRequest{Principal: "person", Op: "supersede", Force: true})
	if err != nil || p.Epoch.N <= d.Plan.Epoch.N {
		t.Fatal(err, p.Epoch)
	}
	for _, m := range p.Members {
		pin := w.nodes[m.ID].repair.reservations[nodeA]
		if pin.Plan != d.Plan.Digest() || m.Raft == pin.Raft {
			t.Fatal("orphan pin lost or reused")
		}
	}
	c, err := b.round(ctx, p)
	if err != nil || c.plan.Digest() != p.Digest() {
		t.Fatal(err)
	}
	if err = c.reserveMembers(ctx, b, "seal"); err != nil {
		t.Fatal(err)
	}
	h := p.Digest()
	b.cfg.RosterVersion = func() uint64 { return c.cut.Roster + 1 }
	next := decision{Plan: p, Signature: ed25519.Sign(b.repair.key, h[:]), Left: []uint64{laptop}}
	if err = b.stage(ctx, next, c.image, c.cut, c.audit, nil); err != ErrChanged {
		t.Fatal("roster drift accepted", err)
	}
	b.cfg.RosterVersion = w.cfgs[nodeB].RosterVersion
	if err = b.stage(ctx, next, c.image, c.cut, c.audit, nil); err != nil {
		t.Fatal(err)
	}
	b.cfg.Peers = w.cfgs[nodeB].Peers
	old, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	b.Recv(nodeA, envelope(kindBootstrap, old))
	if b.m.Epoch != p.Epoch || b.repair.reservations[nodeA].Raft != 0 {
		t.Fatal("lower decision survived supersession")
	}
	w.restart(nodeA)
	for range 400 {
		w.step()
		for len(jobs) > 0 {
			(<-jobs)()
		}
		if w.nodes[nodeA].m.Epoch == p.Epoch && !w.nodes[nodeA].local.provisional && w.nodes[laptop].m.Epoch == p.Epoch {
			return
		}
	}
	t.Fatal(w.nodes[nodeA].Status(), b.Status(), w.nodes[laptop].Status())
}

// removeSealed brings up the epoch of sealedGroup without laptop, which
// sealed it, and removes laptop from it.
func removeSealed(t *testing.T, w *net, jobs chan func()) {
	t.Helper()
	w.partition(laptop)
	for range 200 {
		w.step()
		for len(jobs) > 0 {
			(<-jobs)()
		}
		if w.ready() != nil && !w.nodes[nodeA].local.provisional && !w.nodes[nodeB].local.provisional {
			break
		}
	}
	leader := w.leader()
	if _, err := leader.ChangeMembers(consensus.Change{Node: laptop, Remove: true}, consensus.Change{Node: nodeB, Role: consensus.Learner, Raft: w.nodes[nodeB].Status().Raft}); err != nil {
		t.Fatal(err)
	}
	for range 160 {
		w.step()
		for len(jobs) > 0 {
			(<-jobs)()
		}
		if w.nodes[nodeA].repair.installed.Excluded[laptop] {
			break
		}
	}
	a := w.nodes[nodeA]
	if !a.repair.installed.Excluded[laptop] || slices.Contains(a.repair.installed.Left, laptop) {
		t.Fatal("invitation still active", a.cons.Members())
	}
}

func TestRecoverySealedRemoval(t *testing.T) {
	w, jobs, d := sealedGroup(t)
	removeSealed(t, w, jobs)
	a := w.nodes[nodeA]
	a.cfg.SnapEvery = 1
	a.maybeSnapshot()
	w.heal()
	raw, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		c := w.nodes[laptop]
		c.Recv(nodeA, envelope(kindBootstrap, raw))
		for len(jobs) > 0 {
			(<-jobs)()
		}
		if c.Fresh() || c.repair.fence == nil || c.m.Epoch == d.Plan.Epoch {
			t.Fatal("delayed decision authorized removed member")
		}
		if _, ok := a.ServeSnapshot(laptop, d.Plan.Image); ok {
			t.Fatal("bootstrap served after removal")
		}
		w.crash(laptop)
		w.restart(laptop)
	}
}

func TestSiblingLosingOnlyLearner(t *testing.T) {
	w := threeMembers(t, false)
	w.crash(witness)
	w.partition(nodeB)
	jobs := make(chan func(), 64)
	left := recoverSide(t, w, nodeA, nodeB, jobs, false)
	right := recoverSide(t, w, nodeB, nodeA, jobs, true)
	step := func() {
		w.step()
		for len(jobs) > 0 {
			(<-jobs)()
		}
	}
	for range 100 {
		step()
	}
	a, b := w.nodes[nodeA], w.nodes[nodeB]
	c := w.add(laptop)
	c.cfg.LoadLocal = c.cfg.Store.(*memStore).LoadLocal
	c.cfg.Go = a.cfg.Go
	c.cfg.Exchange = func(ctx context.Context, to uint64, data []byte) ([]byte, error) {
		return w.nodes[to].RecoveryQuery(ctx, laptop, data)
	}
	for _, node := range []*Node{a, b, c} {
		node.cfg.Peers = func() []uint64 { return []uint64{nodeA, nodeB, laptop} }
	}
	if err := c.Join(left.Plan.Epoch, append(a.Members(), member(laptop, consensus.Learner))); err != nil {
		t.Fatal(err)
	}
	for range 30 {
		step()
	}
	change, err := a.ChangeMembers(w.joining(consensus.Change{Node: laptop, Role: consensus.Learner})...)
	if err != nil {
		t.Fatal(err)
	}
	for range 150 {
		step()
	}
	if !isDone(change.Done()) || change.Err() != nil || c.m == nil || c.m.Epoch != left.Plan.Epoch {
		t.Fatal("learner never joined losing branch", c.Status())
	}
	w.heal()
	for range 500 {
		step()
		if c.repair.fence == nil || a.m.Epoch != right.Plan.Epoch {
			continue
		}
		if c.Fresh() || !c.local.provisional || slices.ContainsFunc(b.Members(), func(m consensus.Member) bool { return m.ID == laptop }) {
			t.Fatal("losing learner admitted")
		}
		var h registrar.Restrictions
		if code := h.Hold(registrar.Restriction{Instance: "x", Generation: "g", Effect: "isolate", Origin: c.Origin(), Hi: 1}); code != registrar.CodeOK {
			t.Fatal(code)
		}
		if err := c.persistHeld(h); err != nil {
			t.Fatal(err)
		}
		for range 100 {
			step()
		}
		if !b.local.held.Blocked("x", "g") {
			t.Fatal("lost excluded learner restriction")
		}
		return
	}
	t.Fatal("missing sibling fence", a.Status(), c.Status())
}

func TestRecoveryUnanchoredCreator(t *testing.T) {
	w := newNet(t, nodeA, nodeB)
	w.form(voter(nodeA), member(nodeB, consensus.Learner))
	n := w.nodes[nodeA]
	n.cfg.Peers = func() []uint64 { return []uint64{nodeB} }
	n.cfg.Exchange = func(context.Context, uint64, []byte) ([]byte, error) {
		t.Fatal("unanchored peer asked to self-certify")
		return nil, ErrEvidence
	}
	n.offerAdoption(nodeB, decision{Plan: RecoveryPlan{Epoch: consensus.Epoch{N: ^uint64(0) - 1, Node: nodeB}}})
	if n.repair.fence != nil || n.local.provisional {
		t.Fatal("unverified jump fenced the group")
	}
}
func TestRecoverySnapshotFreshIdentity(t *testing.T) {
	w := newNet(t, nodeA, nodeB)
	w.form(voter(nodeA), member(nodeB, consensus.Learner))
	n := w.nodes[nodeA]
	ref := n.cons.Snapshot()
	old := slices.Clone(n.Members())
	for i := range old {
		if old[i].ID == nodeB {
			old[i].Raft++
		}
	}
	n.repair.installed = &decision{Plan: RecoveryPlan{Image: ref.Digest, Members: old}}
	if _, ok := n.ServeSnapshot(nodeB, ref.Digest); ok {
		t.Fatal("old bootstrap authorized a replacement identity")
	}
}

func TestRecoveryCurrentRemovalQuorum(t *testing.T) {
	w := newNet(t, laptop)
	n := w.nodes[laptop]
	current := []consensus.Member{voter(nodeA), voter(5), voter(6)}
	p := RecoveryPlan{Epoch: consensus.Epoch{N: 2, Node: nodeA}, Members: []consensus.Member{voter(nodeA), voter(nodeB), voter(laptop)}}
	n.cfg.Peers = func() []uint64 { return []uint64{5, 6} }
	n.cfg.Exchange = func(_ context.Context, id uint64, b []byte) ([]byte, error) {
		var q request
		if err := json.Unmarshal(b, &q); err != nil {
			return nil, err
		}
		return json.Marshal(reply{Nonce: q.Nonce, Plan: q.Reservation.Plan, Raft: q.Reservation.Raft, Source: Survivor{Epoch: p.Epoch, Conf: 9, Members: current}})
	}
	raft := voter(laptop).Raft
	if _, removed := n.removalQuorum(context.Background(), p, raft, nil); removed {
		t.Fatal("unattested anchor")
	}
	n.cfg.Peers = func() []uint64 { return []uint64{101, 102, 103, 104, 105, nodeA, 5} }
	exchange := n.cfg.Exchange
	n.cfg.Exchange = func(ctx context.Context, id uint64, b []byte) ([]byte, error) {
		if id != nodeA && id != 5 {
			<-ctx.Done()
			return nil, ctx.Err()
		}
		return exchange(ctx, id, b)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if _, removed := n.removalQuorum(ctx, p, raft, nil); !removed || ctx.Err() != nil {
		t.Fatal("current majority rejected")
	}
}

func TestRecoveryPromotedCreator(t *testing.T) {
	for _, twice := range []bool{false, true} {
		t.Run(fmt.Sprint(twice), func(t *testing.T) { promotedRecovery(t, twice) })
	}
}
func promotedRecovery(t *testing.T, twice bool) {
	w := newNet(t, nodeA, nodeB)
	w.form(voter(nodeA), member(nodeB, consensus.Learner))
	w.run(4 * time.Second)
	w.partition(nodeA)
	jobs := make(chan func(), 32)
	a := w.nodes[nodeA]
	a.cfg.LoadLocal = a.cfg.Store.(*memStore).LoadLocal
	a.cfg.Go = func(f func()) { jobs <- f }
	a.cfg.Peers = func() []uint64 { return []uint64{nodeB} }
	a.cfg.Exchange = func(ctx context.Context, to uint64, b []byte) ([]byte, error) {
		return w.nodes[to].RecoveryQuery(ctx, nodeA, b)
	}
	a.publishApplied()
	d := recoverSide(t, w, nodeB, nodeA, jobs, false)
	if twice {
		w.run(3 * time.Second)
		d = recoverSide(t, w, nodeB, nodeA, jobs, false)
	}
	w.run(5 * time.Second)
	w.heal()
	for range 500 {
		w.step()
		for len(jobs) > 0 {
			(<-jobs)()
		}
		if a.m.Epoch == d.Plan.Epoch && !a.local.provisional {
			return
		}
	}
	t.Fatal(a.Status(), w.nodes[nodeB].Status(), a.repair.fence)
}

func TestRecoveryForgedQuorumNamesSilentAnchor(t *testing.T) {
	w := newNet(t, nodeA, nodeB, laptop)
	w.form(voter(nodeA), voter(nodeB), voter(laptop))
	n := w.nodes[nodeA]
	n.cfg.LoadLocal = n.cfg.Store.(*memStore).LoadLocal
	n.cfg.Peers = func() []uint64 { return []uint64{5, 6, nodeB} }
	n.cfg.Go = func(f func()) { f() }
	p := RecoveryPlan{Epoch: consensus.Epoch{N: ^uint64(0) - 1, Node: 5}, Predecessor: n.m.Epoch, Lineage: n.ancestry()}
	ref := consensus.SnapshotRef{Epoch: p.Epoch, Term: 2, Index: 9, Digest: digest("forged"), Members: []consensus.Member{voter(5), voter(6), voter(nodeB)}}
	answers := 0
	n.cfg.Exchange = func(_ context.Context, id uint64, b []byte) ([]byte, error) {
		if id == nodeB {
			return nil, ErrEvidence
		}
		var q request
		if err := json.Unmarshal(b, &q); err != nil {
			return nil, err
		}
		answers++
		return json.Marshal(reply{Nonce: q.Nonce, Plan: p.Digest(), Raft: id, Ref: &ref, Source: Survivor{Node: id, Epoch: p.Epoch, Members: ref.Members, Conf: 8}})
	}
	n.offerAdoption(6, decision{Plan: p})
	if answers != 2 || n.repair.fence != nil || n.local.provisional {
		t.Fatal("unanchored respondents fenced a healthy member", answers)
	}
}

func TestRecoveryRemovedAfterInterruptedAdd(t *testing.T) {
	w := newNet(t, nodeA, nodeB)
	w.form(voter(nodeA), member(nodeB, consensus.Learner))
	n := w.nodes[nodeB]
	n.cfg.LoadLocal = n.cfg.Store.(*memStore).LoadLocal
	n.cfg.Peers = func() []uint64 { return []uint64{nodeA} }
	n.publishApplied()
	p := RecoveryPlan{Epoch: consensus.Epoch{N: 2, Node: nodeA}, Members: []consensus.Member{voter(nodeA)}, Predecessor: n.m.Epoch, Lineage: n.ancestry()}
	d := decision{Plan: p}
	a, err := n.fenceFor(context.Background(), d, n.incarnation, n.cfg.RosterVersion())
	if err != nil {
		t.Fatal(err)
	}
	n.cfg.Exchange = func(_ context.Context, _ uint64, b []byte) ([]byte, error) {
		var q request
		if err := json.Unmarshal(b, &q); err != nil {
			return nil, err
		}
		if q.Kind != "removed" || q.Reservation.Raft != a.Raft {
			return nil, ErrEvidence
		}
		return json.Marshal(reply{Nonce: q.Nonce, Plan: q.Reservation.Plan, Raft: a.Raft, Source: Survivor{Epoch: p.Epoch, Conf: 9, Members: p.Members}})
	}
	n.adoptVerified(context.Background(), nodeA, d, n.incarnation, n.cfg.RosterVersion())
	if !n.repair.fence.Removed {
		t.Fatal("refused re-add did not discover removal")
	}
}

func TestRecoveryForcedCreationWithGossipedTerminalProof(t *testing.T) {
	w := threeMembers(t, false)
	w.crash(witness)
	a, winner := w.nodes[nodeA], w.nodes[nodeB]
	a.cfg.Peers = func() []uint64 { return []uint64{nodeB} }
	winner.cfg.Peers = func() []uint64 { return []uint64{nodeA} }
	install := func(n *Node, g string) {
		t.Helper()
		cmd := registrar.Command{Kind: registrar.KindInstance, Instance: "x", Key: "instance/x", Generation: g, IfRevision: n.m.Get("instance/x").Revision, Value: []byte(fmt.Sprintf(`{"id":"x","generation":%q}`, g))}
		if result := n.m.Apply(n.m.Applied+1, registrar.Proposal{Principal: "person", Op: "install-" + g, Command: cmd}); result.Err() != nil {
			t.Fatal(result)
		}
		n.publishApplied()
	}
	for _, n := range []*Node{a, winner} {
		n.cfg.LoadLocal = n.cfg.Store.(*memStore).LoadLocal
		install(n, "G")
	}
	proof := registrar.Restriction{Instance: "x", Generation: "G", Origin: a.Origin(), Effect: "isolate", Hi: 1, Permission: "api.read", PermissionHi: 7}
	var held registrar.Restrictions
	if held.Hold(proof) != registrar.CodeOK {
		t.Fatal("terminal proof")
	}
	if err := a.persistHeld(held); err != nil {
		t.Fatal(err)
	}
	msg, err := json.Marshal(restrictionMessage{"x", "G", registrar.Delta{Record: &proof}})
	if err != nil {
		t.Fatal(err)
	}
	winner.receiveRestriction(nodeA, msg)
	w.partition(nodeA)
	install(a, "K")
	if a.local.held.Blocked("x", "G") || winner.local.held.Cells["x/G"].Origins[a.Origin()] != proof {
		t.Fatal("divergent evidence missing")
	}
	recoverSide(t, w, nodeB, nodeA, make(chan func(), 32), false)
	w.heal()
	ctx := context.Background()
	plan, err := winner.PreviewRecovery(ctx, RecoveryRequest{Principal: "owner", Op: "reconcile", Force: true})
	if err != nil || plan.Source != nodeB || len(plan.Survivors) != 2 {
		t.Fatal("forced preview", err, plan.Source)
	}
	c, err := winner.round(ctx, plan)
	if err != nil || c.plan.Digest() != plan.Digest() {
		t.Fatal("forced reprobe", err)
	}
	recovered, err := registrar.DecodeMachine(c.image)
	if err != nil {
		t.Fatal(err)
	}
	cell := recovered.Restrictions().Cells["x/G"]
	if !recovered.ActiveGeneration("x", "G") || cell.Origins[a.Origin()] != proof || !slices.Contains(cell.Ended, "K") {
		t.Fatal("incomplete evidence join", cell)
	}
}

func TestRecoverySuccessiveLearnerCreators(t *testing.T) {
	w := newNet(t, nodeA, nodeB, laptop)
	w.form(voter(nodeA), member(nodeB, consensus.Learner), member(laptop, consensus.Learner))
	w.run(4 * time.Second)
	w.partition(nodeA)
	jobs := make(chan func(), 32)
	a, c := w.nodes[nodeA], w.nodes[laptop]
	for _, n := range []*Node{a, c} {
		n.cfg.LoadLocal = n.cfg.Store.(*memStore).LoadLocal
		n.cfg.Go = func(f func()) { jobs <- f }
		n.publishApplied()
	}
	c.cfg.Peers = func() []uint64 { return []uint64{nodeB} }
	a.cfg.Peers = func() []uint64 { return []uint64{laptop} }
	a.cfg.Exchange = func(ctx context.Context, to uint64, b []byte) ([]byte, error) {
		return w.nodes[to].RecoveryQuery(ctx, nodeA, b)
	}
	first := recoverWithPeers(t, w, nodeB, nodeA, jobs, false, []uint64{laptop})
	raw, err := json.Marshal(first)
	if err != nil {
		t.Fatal(err)
	}
	c.Recv(nodeB, envelope(kindBootstrap, raw))
	for len(jobs) > 0 {
		(<-jobs)()
	}
	if c.m.Epoch != first.Plan.Epoch || !slices.ContainsFunc(c.Members(), func(m consensus.Member) bool { return m.ID == laptop && m.Role == consensus.Learner }) {
		t.Fatal("learner did not install first epoch", c.Status())
	}
	w.crash(nodeB)
	second := recoverSide(t, w, laptop, nodeA, jobs, false)
	w.run(5 * time.Second)
	w.heal()
	for range 500 {
		w.step()
		for len(jobs) > 0 {
			(<-jobs)()
		}
		if a.m.Epoch == second.Plan.Epoch && !a.local.provisional {
			return
		}
	}
	t.Fatal(a.Status(), c.Status(), a.repair.fence)
}

func TestRecoveryPendingLearnerWithoutAttestationMajority(t *testing.T) {
	_, _, d := sealedGroup(t)
	const x = 7
	w := newNet(t, nodeA, nodeB, x)
	w.form(voter(nodeA), voter(nodeB), voter(x))
	n := w.nodes[x]
	n.cfg.LoadLocal = n.cfg.Store.(*memStore).LoadLocal
	n.cfg.Peers = func() []uint64 { return []uint64{nodeB, 5, 6} }
	jobs := make(chan func(), 4)
	n.cfg.Go = func(f func()) { jobs <- f }
	n.publishApplied()
	a, err := n.fenceFor(context.Background(), d, n.incarnation, n.cfg.RosterVersion())
	if err != nil || a.Manual {
		t.Fatal(err, a)
	}
	current := []consensus.Member{voter(nodeB), voter(5), voter(6)}
	n.cfg.Exchange = func(_ context.Context, id uint64, b []byte) ([]byte, error) {
		var q request
		if err := json.Unmarshal(b, &q); err != nil {
			return nil, err
		}
		r := reply{Nonce: q.Nonce, Plan: q.Reservation.Plan, Source: Survivor{Node: id, Epoch: d.Plan.Epoch, Conf: 9, Members: current}}
		switch q.Kind {
		case "attest":
			if id != nodeB {
				return nil, ErrEvidence
			}
			r.Raft = voter(nodeB).Raft
			r.Ref = &consensus.SnapshotRef{Epoch: d.Plan.Epoch, Index: max(9, d.Plan.Base), Term: 2, Digest: digest("current"), Members: current}
		case "removed":
			r.Source.Node = 0 // removalStatus returns the shared configuration only.
			r.Raft = a.Raft
		default:
			return nil, ErrEvidence
		}
		return json.Marshal(r)
	}
	for range gossipEvery {
		n.Tick()
	}
	for len(jobs) > 0 {
		(<-jobs)()
	}
	if !n.repair.fence.Removed {
		t.Fatal("pending learner ignored snapshot-only voters")
	}
	for range gossipEvery {
		n.Tick()
	}
	if len(jobs) != 0 {
		t.Fatal("removed learner kept retrying")
	}
}

// A fenced learner whose overlay holds a pending denial cannot scan for
// readmission. A reachable creator still attests, so discovery of its
// removal must not wait for the scan.
func TestRecoveryUncertainPendingLearnerDiscoversRemoval(t *testing.T) {
	_, _, d := sealedGroup(t)
	if d.Plan.Epoch.Node != nodeA {
		t.Fatal("creator", d.Plan.Epoch)
	}
	const x = 7
	w := newNet(t, nodeA, nodeB, x)
	w.form(voter(nodeA), voter(nodeB), voter(x))
	n := w.nodes[x]
	n.cfg.LoadLocal = n.cfg.Store.(*memStore).LoadLocal
	n.cfg.Peers = func() []uint64 { return []uint64{nodeA, nodeB, 5} }
	jobs := make(chan func(), 4)
	n.cfg.Go = func(f func()) { jobs <- f }
	n.publishApplied()
	a, err := n.fenceFor(context.Background(), d, n.incarnation, n.cfg.RosterVersion())
	if err != nil || a.Manual {
		t.Fatal(err, a)
	}
	var h registrar.Restrictions
	for i := range registrar.MaxCells {
		r := registrar.Restriction{Instance: fmt.Sprint("i", i), Generation: "g", Origin: "o", Effect: "isolate", Hi: 1}
		if h.MergeIsolation(r.Instance, r.Generation, registrar.Evidence{}, &r) != registrar.CodeOK {
			t.Fatal("seed cell", i)
		}
	}
	late := registrar.Restriction{Instance: "late", Generation: "g", Origin: "o", Effect: "isolate", Hi: 1}
	next := h.Clone()
	n.local.mu.Lock()
	err = n.persistHeld(h)
	full := next.MergeIsolation(late.Instance, late.Generation, registrar.Evidence{}, &late)
	deferred := n.deferRestriction(restrictionMessage{late.Instance, late.Generation, registrar.Delta{Record: &late}})
	pending := n.local.closed() && n.local.pending != nil
	n.local.mu.Unlock()
	if err != nil || full != registrar.CodeFull || deferred != nil || !pending {
		t.Fatal("seed pending denial", err, full, deferred)
	}
	current := []consensus.Member{voter(nodeA), voter(nodeB), voter(5)}
	var mu sync.Mutex
	asked := map[string]int{}
	n.cfg.Exchange = func(_ context.Context, id uint64, b []byte) ([]byte, error) {
		var q request
		if err := json.Unmarshal(b, &q); err != nil {
			return nil, err
		}
		mu.Lock()
		asked[q.Kind]++
		mu.Unlock()
		r := reply{Nonce: q.Nonce, Plan: q.Reservation.Plan, Source: Survivor{Node: id, Epoch: d.Plan.Epoch, Conf: 9, Members: current}}
		switch q.Kind {
		case "attest":
			if id != nodeA {
				return nil, ErrEvidence
			}
			r.Raft = voter(nodeA).Raft
			r.Ref = &consensus.SnapshotRef{Epoch: d.Plan.Epoch, Index: max(9, d.Plan.Base), Term: 2, Digest: digest("current"), Members: current}
		case "removed":
			r.Source.Node = 0
			r.Raft = a.Raft
		default:
			return nil, ErrEvidence
		}
		return json.Marshal(r)
	}
	for range gossipEvery {
		n.Tick()
	}
	for len(jobs) > 0 {
		(<-jobs)()
	}
	if asked["attest"] == 0 || asked["add"] != 0 {
		t.Fatal("scenario", asked)
	}
	if !n.repair.fence.Removed {
		t.Fatal("pending learner never queried the removal quorum")
	}
}

func TestRecoveryRemovalLargeRoster(t *testing.T) {
	w := newNet(t, laptop)
	n := w.nodes[laptop]
	voters := []consensus.Member{voter(nodeA), voter(nodeB), voter(5)}
	p := RecoveryPlan{Epoch: consensus.Epoch{N: 2, Node: nodeA}, Members: voters}
	peers := make([]uint64, 255)
	for i := range peers {
		peers[i] = uint64(i + 10)
	}
	peers[0], peers[254] = nodeA, nodeB
	n.cfg.Peers = func() []uint64 { return peers }
	n.cfg.Exchange = func(ctx context.Context, id uint64, b []byte) ([]byte, error) {
		if id != nodeA && id != nodeB {
			if id%8 != 0 {
				return nil, ErrEvidence
			}
			<-ctx.Done()
			return nil, ctx.Err()
		}
		var q request
		if err := json.Unmarshal(b, &q); err != nil {
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(300 * time.Millisecond):
		}
		return json.Marshal(reply{Nonce: q.Nonce, Plan: q.Reservation.Plan, Raft: q.Reservation.Raft, Source: Survivor{Epoch: p.Epoch, Conf: 9, Members: voters}})
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, removed := n.removalQuorum(ctx, p, voter(laptop).Raft, nil); !removed || ctx.Err() != nil {
		t.Fatal("slow majority starved")
	}
}
