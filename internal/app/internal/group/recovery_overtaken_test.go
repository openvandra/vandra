package group

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"
)

// nodeB's own attempt fails once it is sealed, and before its seals are
// taken back nodeB installs a lower decision nodeA had signed. The higher
// seals are still taken back, across a restart: left behind, they would
// refuse every later recovery nodeB starts.
func TestAFailedAttemptIsAbortedAfterAnotherIsInstalled(t *testing.T) {
	shortSeal(t)
	w, jobs, lower := sealedGroup(t)
	b, c := w.nodes[nodeB], w.nodes[laptop]
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	b.cfg.Peers = func() []uint64 { return []uint64{laptop} }
	b.cfg.Exchange = func(ctx context.Context, _ uint64, data []byte) ([]byte, error) {
		var q request
		if err := json.Unmarshal(data, &q); err != nil {
			return nil, err
		}
		out, err := c.RecoveryQuery(ctx, nodeB, data)
		if q.Kind == "seal" {
			time.Sleep(sealWindow)
		}
		return out, err
	}
	req := RecoveryRequest{Principal: "person", Op: "overtaken", Force: true}
	p, err := b.PreviewRecovery(ctx, req)
	if err != nil || p.Epoch.N <= lower.Plan.Epoch.N {
		t.Fatal("scenario", err, p.Epoch)
	}
	if _, err = b.ExecuteRecovery(ctx, req, p.Digest()); !errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil {
		t.Fatal("scenario", err)
	}
	for _, n := range []*Node{b, c} {
		if r := n.repair.reservations[nodeB]; r.Plan != p.Digest() || r.Aborted {
			t.Fatal("scenario", r)
		}
	}
	b.cfg.Peers, b.cfg.Exchange = w.cfgs[nodeB].Peers, w.cfgs[nodeB].Exchange
	raw, err := json.Marshal(lower)
	if err != nil {
		t.Fatal(err)
	}
	b.Recv(nodeA, envelope(kindBootstrap, raw))
	if len(jobs) != 1 {
		t.Fatal("scenario", len(jobs))
	}
	(<-jobs)()
	if b.m.Epoch != lower.Plan.Epoch {
		t.Fatal("the lower decision was not installed", b.m.Epoch)
	}

	w.crash(nodeB)
	w.restart(nodeB)
	b = w.nodes[nodeB]
	settled := func() bool {
		return b.repair.reservations[nodeB].Aborted && c.repair.reservations[nodeB].Aborted && b.repair.preparing == nil && len(b.repair.abortQueue) == 0 && !b.local.provisional
	}
	for range 400 {
		if settled() {
			break
		}
		w.step()
		for len(jobs) > 0 {
			(<-jobs)()
		}
	}
	if !settled() {
		t.Fatal("a seal outlived its attempt", b.repair.reservations[nodeB], c.repair.reservations[nodeB], b.repair.preparing, b.repair.abortQueue)
	}
	if _, err = b.PreviewRecovery(ctx, RecoveryRequest{Principal: "person", Op: "again", Force: true}); err != nil {
		t.Fatal("cannot recover again", err)
	}
}
