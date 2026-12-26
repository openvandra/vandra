package group

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app/internal/consensus"
)

func noPath() error { return fmt.Errorf("%w: connection refused", ErrUnreachable) }

// A Node whose dials fail at once is missing after the probe window, and
// recovery completes without it, unless it was heard from just before.
func TestRecoveryWithoutAnUnreachableNode(t *testing.T) {
	// A third voter, as unreachable as nodeB, so that nodeA still survives
	// alone and without a majority.
	w := newNet(t, nodeA, nodeB, laptop)
	w.form(voter(nodeA), voter(nodeB), voter(laptop))
	w.crash(nodeB)
	w.crash(laptop)
	n := w.nodes[nodeA]
	n.cfg.LoadLocal = n.cfg.Store.(*memStore).LoadLocal
	n.cfg.Go = func(func()) {}
	n.cfg.Peers = func() []uint64 { return []uint64{nodeB, laptop} }
	n.cfg.Exchange = func(context.Context, uint64, []byte) ([]byte, error) { return nil, noPath() }
	n.publishApplied()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	req := RecoveryRequest{Principal: "owner", Op: "offline", Force: true}
	n.seen[nodeB] = w.now
	if _, err := n.PreviewRecovery(ctx, req); !errors.Is(err, ErrEvidence) {
		t.Fatal("left out a Node heard from just now", err)
	}
	delete(n.seen, nodeB)
	p, err := n.PreviewRecovery(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if _, missing := p.Missing[nodeB]; !missing || len(p.Survivors) != 1 || len(p.Members) != 1 {
		t.Fatal("the unreachable Node is not missing", p.Missing, p.Survivors, p.Members)
	}
	type outcome struct {
		epoch consensus.Epoch
		err   error
	}
	done := make(chan outcome, 1)
	go func() {
		e, err := n.ExecuteRecovery(ctx, req, p.Digest())
		done <- outcome{e, err}
	}()
	installed := func() bool {
		n.mu.Lock()
		defer n.mu.Unlock()
		return n.repair.installed != nil
	}
	for !installed() {
		select {
		case got := <-done:
			t.Fatal("recovery ended before its epoch was installed", got.err)
		case <-time.After(20 * time.Millisecond):
		}
	}
	// Only the wait for readiness is left, so the clock may move.
	w.run(20 * time.Second)
	if got := <-done; got.err != nil || got.epoch != p.Epoch {
		t.Fatal(got.epoch, got.err)
	}
}

// A Node that comes back within the window still gives its evidence.
func TestRecoveryProbeOutlastsAShortOutage(t *testing.T) {
	n := newNet(t, nodeA).nodes[nodeA]
	calls := 0
	n.cfg.Exchange = func(_ context.Context, id uint64, b []byte) ([]byte, error) {
		if calls++; calls == 1 {
			return nil, noPath()
		}
		var q request
		if err := json.Unmarshal(b, &q); err != nil {
			return nil, err
		}
		return json.Marshal(reply{Nonce: q.Nonce, Source: Survivor{Node: id}})
	}
	got := n.probePeers(context.Background(), []uint64{nodeB}, newIncarnation(), newIncarnation())[0]
	if got.err != nil || got.silent || got.reply.Source.Node != nodeB || calls != 2 {
		t.Fatal(got, calls)
	}
}
