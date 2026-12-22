package group

import (
	"context"
	"errors"
	"testing"

	"github.com/Bowl42/vandra/internal/app/internal/consensus"
)

// A scan that outlasts the first attempt answers the attempt after it. The
// tail is read once, and another asker is still told busy.
func TestRecoveryRetryJoinsItsOwnScan(t *testing.T) {
	w := newNet(t, nodeA, nodeB)
	w.form(voter(nodeA), voter(nodeB))
	b := w.nodes[nodeB]
	b.cfg.LoadLocal = b.cfg.Store.Load
	b.cfg.Peers = func() []uint64 { return []uint64{nodeA} }
	b.publishApplied()
	// A second read of the tail would close entered again and panic.
	stalled := stalledTail{b.cons, b.cons.(tailSource), make(chan struct{}), make(chan struct{})}
	b.cons = stalled
	attempts := 0
	w.nodes[nodeA].cfg.Exchange = func(ctx context.Context, _ uint64, q []byte) ([]byte, error) {
		if attempts++; attempts == 2 {
			<-stalled.entered
			if _, err := b.capture(ctx, nodeA, newIncarnation(), ""); !errors.Is(err, consensus.ErrBusy) {
				t.Error("another asker was not told busy", err)
			}
			close(stalled.release)
		}
		return b.RecoveryQuery(ctx, nodeA, q)
	}
	got := w.nodes[nodeA].probePeers(context.Background(), []uint64{nodeB}, newIncarnation(), newIncarnation())[0]
	if got.err != nil || got.reply.Source.Node != nodeB || attempts < 2 {
		t.Fatal(got.err, got.reply.Source.Node, attempts)
	}
}
