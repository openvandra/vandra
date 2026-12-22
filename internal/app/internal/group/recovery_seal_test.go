package group

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"
)

// sealing is a group of nodeA, nodeB and laptop whose laptop is silent.
// atSeal answers for nodeB when nodeA seals its plan with it; the rest of
// nodeB's answers are its own.
func sealing(t *testing.T, atSeal func(ctx context.Context, a, b *Node, q []byte) ([]byte, error)) (a, b *Node, req RecoveryRequest, p RecoveryPlan) {
	t.Helper()
	w := newNet(t, nodeA, nodeB, laptop)
	w.form(voter(nodeA), voter(nodeB), voter(laptop))
	a, b = w.nodes[nodeA], w.nodes[nodeB]
	a.cfg.Peers = func() []uint64 { return []uint64{nodeB, laptop} }
	b.cfg.Peers = func() []uint64 { return []uint64{nodeA, laptop} }
	for _, n := range []*Node{a, b} {
		n.cfg.LoadLocal = n.cfg.Store.(*memStore).LoadLocal
		n.publishApplied()
	}
	a.cfg.Exchange = func(ctx context.Context, to uint64, data []byte) ([]byte, error) {
		if to == laptop {
			<-ctx.Done()
			return nil, ctx.Err()
		}
		var q request
		if err := json.Unmarshal(data, &q); err != nil {
			return nil, err
		}
		if q.Kind == "seal" {
			return atSeal(ctx, a, b, data)
		}
		return b.RecoveryQuery(ctx, nodeA, data)
	}
	req = RecoveryRequest{Principal: "person", Op: "seal", Force: true}
	p, err := a.PreviewRecovery(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if _, missing := p.Missing[laptop]; !missing || len(p.Members) != 2 {
		t.Fatal("scenario", p.Missing, p.Members)
	}
	return a, b, req, p
}

// A Node the plan leaves out is heard from while the plan is sealed. The
// plan is not installed, and its seals are taken back.
func TestExecuteRefusesAMissingNodeHeardWhileSealing(t *testing.T) {
	a, b, req, p := sealing(t, func(ctx context.Context, a, b *Node, q []byte) ([]byte, error) {
		_, _ = a.RecoveryQuery(ctx, laptop, []byte("{}"))
		return b.RecoveryQuery(ctx, nodeA, q)
	})
	old := a.m.Epoch
	// Once installed, it would wait for a readiness that never comes.
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if _, err := a.ExecuteRecovery(ctx, req, p.Digest()); !errors.Is(err, ErrChanged) {
		t.Fatal("installed without a Node that came back", err)
	}
	if a.m.Epoch != old || a.repair.installed != nil || b.repair.reservations[nodeA].Plan != p.Digest() {
		t.Fatal("scenario", a.m.Epoch, b.repair.reservations[nodeA])
	}
	// The first pass closes this Node's own seal, the second nodeB's.
	a.retryAbort()
	a.retryAbort()
	if !a.repair.reservations[nodeA].Aborted || !b.repair.reservations[nodeA].Aborted {
		t.Fatal("a seal outlived its plan")
	}
}

// A Node that stays silent does not stop its plan.
func TestExecuteInstallsWithoutASilentNode(t *testing.T) {
	a, _, req, p := sealing(t, func(ctx context.Context, _, b *Node, q []byte) ([]byte, error) {
		return b.RecoveryQuery(ctx, nodeA, q)
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := a.ExecuteRecovery(ctx, req, p.Digest()); done <- err }()
	for {
		a.mu.Lock()
		installed := a.repair.installed != nil
		a.mu.Unlock()
		if installed {
			break
		}
		select {
		case err := <-done:
			t.Fatal("recovery ended before its epoch was installed", err)
		case <-time.After(20 * time.Millisecond):
		}
	}
	// Only the wait for readiness is left.
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) || a.m.Epoch != p.Epoch {
		t.Fatal(err, a.m.Epoch)
	}
}

func shortSeal(t *testing.T) {
	was := sealWindow
	sealWindow = 500 * time.Millisecond
	t.Cleanup(func() { sealWindow = was })
}

// A member that goes out of reach fails the seal within its window, though
// the request itself has no deadline.
func TestSealEndsWithoutAMember(t *testing.T) {
	shortSeal(t)
	a, _, req, p := sealing(t, func(context.Context, *Node, *Node, []byte) ([]byte, error) { return nil, noPath() })
	old := a.m.Epoch
	done := make(chan error, 1)
	go func() { _, err := a.ExecuteRecovery(context.Background(), req, p.Digest()); done <- err }()
	select {
	case err := <-done:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal(err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the seal never ended")
	}
	if a.m.Epoch != old || a.repair.preparing == nil || !a.repair.preparing.Aborting {
		t.Fatal("the failed seal was not aborted", a.m.Epoch, a.repair.preparing)
	}
}

// A last seal answered only after the window closed does not install its
// plan, though it was given.
func TestSealAnsweredLateIsAborted(t *testing.T) {
	shortSeal(t)
	a, b, req, p := sealing(t, func(ctx context.Context, _, b *Node, q []byte) ([]byte, error) {
		out, err := b.RecoveryQuery(ctx, nodeA, q)
		time.Sleep(sealWindow)
		return out, err
	})
	old := a.m.Epoch
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if _, err := a.ExecuteRecovery(ctx, req, p.Digest()); !errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil {
		t.Fatal("installed after its window", err)
	}
	if a.m.Epoch != old || a.repair.installed != nil {
		t.Fatal("installed after its window", a.m.Epoch)
	}
	a.retryAbort()
	a.retryAbort()
	if !a.repair.reservations[nodeA].Aborted || !b.repair.reservations[nodeA].Aborted {
		t.Fatal("a seal outlived its plan")
	}
}
