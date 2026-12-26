package group

import (
	"context"
	"crypto/ed25519"
	"errors"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app/internal/consensus"
	"github.com/openvandra/vandra/internal/app/internal/registrar"
)

func TestVerifiedSiblingOrderAndEligibility(t *testing.T) {
	parent := consensus.Epoch{N: 1, Node: 1}
	shared := ancestor{Epoch: parent, Creation: digest("common")}
	left := []ancestor{shared, {Epoch: consensus.Epoch{N: 2, Node: 1}, Creation: digest("left")}}
	win := RecoveryPlan{Predecessor: parent, Epoch: consensus.Epoch{N: 2, Node: 2}, Lineage: []ancestor{shared}, Members: []consensus.Member{voter(2)}, Survivors: []Survivor{{Node: 2, Epoch: parent, Members: []consensus.Member{voter(1), voter(2)}}}}
	if !sharedHistory(left, win) || !left[1].Epoch.Less(win.Epoch) || !win.eligible(1) || win.eligible(4) {
		t.Fatal("sibling eligibility")
	}
	win.Lineage[0].Creation = digest("conflicting")
	if sharedHistory(left, win) {
		t.Fatal("conflicting ancestor")
	}
}

func TestNarrowBeforeBarrier(t *testing.T) {
	w := newNet(t, nodeA)
	w.form(voter(nodeA))
	n := w.nodes[nodeA]
	n.cfg.LoadLocal = n.cfg.Store.(*memStore).LoadLocal
	n.local.provisional = true
	if _, err := n.Get(context.Background(), "x"); !errors.Is(err, registrar.ErrUnavailable) {
		t.Fatal(err)
	}
	if _, err := n.List(context.Background(), ""); !errors.Is(err, registrar.ErrUnavailable) {
		t.Fatal(err)
	}
	if _, err := n.GetLinear(context.Background(), "x"); !errors.Is(err, registrar.ErrUnavailable) {
		t.Fatal(err)
	}
	r := registrar.Restriction{Instance: "x", Generation: "g", Origin: "synthetic", Effect: "revoke", Permission: "api.read"}
	res := n.m.Apply(n.m.Applied+1, registrar.Proposal{Principal: "person", Op: "install", Command: registrar.Command{Kind: registrar.KindInstance, Key: "instance/x", Instance: "x", Generation: "g", Value: []byte(`{"id":"x","generation":"g"}`)}})
	if res.Code != registrar.CodeOK {
		t.Fatal(res)
	}
	if err := n.cfg.Store.Update(context.Background(), n.m.Save); err != nil {
		t.Fatal(err)
	}
	n.publishApplied()
	for _, effect := range []string{"revoke", "disable", "purge"} {
		r.Effect = effect
		if effect != "revoke" {
			r.Permission = ""
		}
		if _, err := n.Take(r, res.Revision); err != nil {
			t.Fatal(err)
		}
	}
	n.Stop()
	reopened, err := New(context.Background(), n.cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !reopened.Restricted("x", "g", "api.read", nil) || reopened.Watermark("x", "g", "api.read", "synthetic") != 1 || len(reopened.local.held.Rows) != 3 {
		t.Fatal("lost local denial before barrier")
	}
}

func TestRecoveryRestartsBeforeElection(t *testing.T) {
	w := newNet(t, nodeA, nodeB)
	w.form(voter(nodeA), member(nodeB, consensus.Learner))
	jobs := make(chan func(), 16)
	for id, n := range w.nodes {
		n.cfg.LoadLocal = n.cfg.Store.(*memStore).LoadLocal
		n.cfg.Go = func(f func()) { jobs <- f }
		n.cfg.Peers = func() []uint64 { return []uint64{3 - id} }
		n.cfg.Exchange = func(ctx context.Context, to uint64, b []byte) ([]byte, error) {
			return w.nodes[to].RecoveryQuery(ctx, id, b)
		}
		n.publishApplied()
		w.cfgs[id] = n.cfg
	}
	n := w.nodes[nodeB]
	ctx := context.Background()
	req := RecoveryRequest{Principal: "owner", Op: "recover"}
	if _, err := n.PreviewRecovery(ctx, req); !errors.Is(err, ErrMajorityReachable) {
		t.Fatal(err)
	}
	req.Force = true
	p, err := n.PreviewRecovery(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if p.Members[1].Role != consensus.Voter || p.Members[0].Role != consensus.Learner {
		t.Fatal(p.Members)
	}
	c, err := n.round(ctx, p)
	if err != nil || c.plan.Digest() != p.Digest() {
		t.Fatal(err, c.plan, p)
	}
	if err = c.reserveMembers(ctx, n, "seal"); err != nil {
		t.Fatal(err)
	}
	h := p.Digest()
	d := decision{Plan: p, Signature: ed25519.Sign(n.repair.key, h[:]), Left: []uint64{nodeA}}
	if err = n.stage(ctx, d, c.image, c.cut, c.audit, nil); err != nil {
		t.Fatal(err)
	}
	n.Stop()
	n, err = New(ctx, w.cfgs[nodeB])
	if err != nil {
		t.Fatal(err)
	}
	w.nodes[nodeB] = n
	if err = n.Start(); err != nil {
		t.Fatal(err)
	}
	if n.Fresh() || n.repair.installed == nil || len(n.repair.installed.Left) != 1 {
		t.Fatal("lost provisional state")
	}
	for range 100 {
		w.step()
		for len(jobs) > 0 {
			(<-jobs)()
		}
		if !n.local.provisional && w.nodes[nodeA].m.Epoch == p.Epoch {
			break
		}
	}
	if n.local.provisional || n.Status().Term <= 1 || w.nodes[nodeA].m.Epoch != p.Epoch {
		t.Fatal(n.Status(), w.nodes[nodeA].Status())
	}
	everyFileCounts(t, w.cfgs[nodeA].Dir)
	everyFileCounts(t, w.cfgs[nodeB].Dir)
	deadline, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	if got, err := n.ExecuteRecovery(deadline, req, h); err != nil || got != p.Epoch {
		t.Fatal(got, err)
	}
	if _, err = n.ExecuteRecovery(deadline, req, [32]byte{}); !errors.Is(err, registrar.ErrOpConflict) {
		t.Fatal(err)
	}
}

func TestRecoveryPartialAuthority(t *testing.T) {
	w := newNet(t, nodeA)
	cfg := w.nodes[nodeA].cfg
	cfg.LoadLocal = func(context.Context) (map[string][]byte, error) {
		return map[string][]byte{"pending": []byte("{}")}, nil
	}
	if _, err := New(context.Background(), cfg); !errors.Is(err, ErrEvidence) {
		t.Fatal(err)
	}
}
