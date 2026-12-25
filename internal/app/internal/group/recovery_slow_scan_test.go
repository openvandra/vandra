package group

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app/internal/consensus"
)

// slowScan is a group of nodeA and its learner nodeB, in which nodeB's scan
// of its tail waits: a scanning Node is up whatever its role. A second read of the tail would close entered again and panic.
func slowScan(t *testing.T) (a, b *Node, stalled stalledTail) {
	t.Helper()
	w := newNet(t, nodeA, nodeB)
	w.form(voter(nodeA), member(nodeB, consensus.Learner))
	a, b = w.nodes[nodeA], w.nodes[nodeB]
	a.cfg.Peers = func() []uint64 { return []uint64{nodeB} }
	b.cfg.Peers = func() []uint64 { return []uint64{nodeA} }
	for _, n := range []*Node{a, b} {
		n.cfg.LoadLocal = n.cfg.Store.(*memStore).LoadLocal
		n.publishApplied()
	}
	stalled = stalledTail{b.cons, b.cons.(tailSource), make(chan struct{}), make(chan struct{})}
	b.cons = stalled
	return a, b, stalled
}

// A retry is told that the scan its first attempt started still runs, and
// gets the result once it is done. The tail is read once, and another asker
// is told busy.
func TestRecoveryRetryGetsItsOwnScan(t *testing.T) {
	a, b, stalled := slowScan(t)
	attempts := 0
	a.cfg.Exchange = func(ctx context.Context, _ uint64, q []byte) ([]byte, error) {
		attempts++
		answer, err := b.RecoveryQuery(ctx, nodeA, q)
		if attempts != 2 {
			return answer, err
		}
		var r reply
		if err != nil || json.Unmarshal(answer, &r) != nil || !r.Scanning || r.Source.Node != 0 {
			t.Error("a retry was not told of the running scan", err, r)
		}
		if _, err := b.capture(ctx, nodeA, newIncarnation(), ""); !errors.Is(err, consensus.ErrBusy) {
			t.Error("another asker was not told busy", err)
		}
		b.mu.Lock()
		s := b.repair.scan
		b.mu.Unlock()
		close(stalled.release)
		<-s.done
		return answer, err
	}
	got := a.probePeers(context.Background(), []uint64{nodeB}, newIncarnation(), newIncarnation())[0]
	if got.err != nil || got.reply.Source.Node != nodeB || attempts != 3 {
		t.Fatal(got.err, got.reply.Source.Node, attempts)
	}
}

// A Node whose scan outlasts the window is up: the round ends without a
// plan rather than leave it out.
func TestRecoveryScanPastTheWindowIsNotMissing(t *testing.T) {
	a, b, stalled := slowScan(t)
	defer close(stalled.release)
	a.cfg.Exchange = func(ctx context.Context, _ uint64, q []byte) ([]byte, error) {
		return b.RecoveryQuery(ctx, nodeA, q)
	}
	p, err := a.PreviewRecovery(context.Background(), RecoveryRequest{Principal: "person", Op: "slow", Force: true})
	if !errors.Is(err, ErrEvidence) {
		t.Fatal("left out a Node that was scanning", err, p.Missing)
	}
}

// A finished scan answers its asker again only until it expires, as its
// pages do.
func TestExpiredScanIsNotReused(t *testing.T) {
	w := newNet(t, nodeA)
	w.form(voter(nodeA))
	n := w.nodes[nodeA]
	nonce, attempt := newIncarnation(), newIncarnation()
	scan := func() *probeImage {
		p, err := n.capture(context.Background(), nodeA, nonce, attempt)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	first := scan()
	if scan() != first {
		t.Fatal("a finished scan was not reused")
	}
	first.expires = time.Now().Add(-time.Second)
	if again := scan(); again == first || !time.Now().Before(again.expires) {
		t.Fatal("an expired scan was reused")
	}
}
