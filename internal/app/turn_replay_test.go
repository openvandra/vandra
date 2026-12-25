package app

import (
	"bytes"
	"context"
	"errors"
	"math"
	"testing"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/prices"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

type replayGate struct {
	*meteredGate
	cancel context.CancelFunc
	after  int
}

func (g *replayGate) ReadLines(r LineRange, project bool, m Meter) ([]LineRead, error) {
	return readRange(g.meteredGate, r, project, m)
}

func (g *replayGate) StreamLines(ctx context.Context, r LineRange, project bool, m Meter, each func([]LineRead) error) error {
	if g.cancel == nil {
		return streamRange(ctx, g.meteredGate, r, project, m, each)
	}
	if g.after > 0 {
		r.Lines = g.after
		got, err := g.ReadLines(r, project, m)
		if err != nil {
			return err
		}
		if err := each(got); err != nil {
			return err
		}
	}
	g.cancel()
	g.cancel = nil
	return ctx.Err()
}

func TestInterruptedV16Replay(t *testing.T) {
	for _, tc := range []struct {
		name  string
		after int
	}{{"beforeFirst", 0}, {"afterBatch", 1}} {
		t.Run(tc.name, func(t *testing.T) {
			testInterruptedReplay(t, tc.after)
		})
	}
}

func testInterruptedReplay(t *testing.T, after int) {
	startsProcesses(t)
	var agent *replayGate
	f := newFixtureWith(t, func(g *gate) Agent {
		agent = &replayGate{meteredGate: &meteredGate{gate: g}}
		return agent
	})
	create(f)
	f.stop()
	cache := newMemTranscripts()
	restart := func() *transcripts {
		f.app = New(f.offered)
		f.app.TranscriptIndex = cache
		f.srv = openState(f.app, f.store)
		return f.app.transcripts
	}
	tr := restart()
	ref := SessionRef{ID: sid}
	writeGateUse(t, f.agent, ref, "first", "vandra-relay", "relay", "claude-x", 1000, 200000)
	writeGateUse(t, f.agent, ref, "last", "vandra-relay", "relay", "claude-x", 3000, 200000)
	c, err := prices.FromModelsDev([]byte(`{"anthropic":{"models":{"claude-x":{"cost":{"input":2,"output":1}}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	old := priceSnapshot{catalog: prices.New(c), book: newPriceBook(map[string]*apppb.Provider{"relay": relayAt(nil)}, nil)}
	reference := &apppb.PriceReference{By: &apppb.PriceReference_Catalog{Catalog: "anthropic"}}
	next := priceSnapshot{catalog: old.catalog, book: newPriceBook(map[string]*apppb.Provider{"relay": relayAt(reference)}, nil)}
	kept := map[string]*scanning{}
	pass := func(h transcriptHead, p priceSnapshot) {
		t.Helper()
		if err := f.app.scanTurns(f.ctx, sid, h, p, kept); err != nil {
			t.Fatal(err)
		}
	}
	if err := tr.warm(f.ctx, sid); err != nil {
		t.Fatal(err)
	}
	pass(tr.heads()[sid], old)
	scan := readTurnScanState(t, f, sid)
	if scan.Scanned != 2 {
		t.Fatalf("initial scan: %v", scan)
	}
	scan.Pricing = nil
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error { return saveScan(tx, sid, scan) }); err != nil {
		t.Fatal(err)
	}
	key := tr.indexes[sid].key
	head := cache.heads[key]
	head.Reindex, head.Items = true, 0
	cache.heads[key] = head
	clear(cache.usage)
	clear(kept)
	tr = restart()
	ctx, cancel := context.WithCancel(f.ctx)
	defer cancel()
	agent.cancel, agent.after = cancel, after
	if _, err := tr.read(ctx, transcript(sid), 0, 10, 4096, false, next); !errors.Is(err, context.Canceled) {
		t.Fatalf("interrupted read: %v", err)
	}
	x := tr.indexes[sid]
	if x.items != after {
		t.Fatalf("indexed %d before cancellation", x.items)
	}
	if _, ok := tr.heads()[sid]; ok || !cache.heads[key].Reindex {
		t.Error("published incomplete head")
	}
	// Give the scanner the interrupted prefix before any other read can catch up.
	pass(transcriptHead{index: x, epoch: x.epoch, start: x.base, items: x.head()}, next)
	check := func(n int64, cost float64) {
		t.Helper()
		sum, rows := readModelCallsState(t, f, sid)
		got := readTurnScanState(t, f, sid)
		if got.Scanned != uint64(n) || !bytes.Equal(got.Pricing, next.sum()) || !bytes.Equal(got.Epoch, scan.Epoch) ||
			sum.GetUsage().GetRequests() != n || math.Abs(sum.GetUsage().GetCost()-cost) > 1e-9 || len(rows) != int(n) || rows[2].GetUsage().GetInput() != 3000 {
			t.Errorf("incomplete replay: %v %v (%d rows)", got, sum, len(rows))
		}
	}
	check(2, .010)
	writeGateUse(t, f.agent, ref, "extra", "vandra-relay", "relay", "claude-x", 1000, 200000)
	for range 2 {
		if err := tr.warm(f.ctx, sid); err != nil {
			t.Fatal(err)
		}
		pass(tr.heads()[sid], next)
		check(3, .013)
		tr = restart()
		clear(kept)
	}

	// Even a successful refresh may still fall short of the saved scan.
	if err := tr.warm(f.ctx, sid); err != nil {
		t.Fatal(err)
	}
	ahead := readTurnScanState(t, f, sid)
	ahead.Scanned++
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error { return saveScan(tx, sid, ahead) }); err != nil {
		t.Fatal(err)
	}
	before, details := readModelCallsState(t, f, sid)
	if err := f.app.scanTurns(f.ctx, sid, tr.heads()[sid], old, kept); !errors.Is(err, errStaleHead) {
		t.Fatalf("short refresh: %v", err)
	}
	sum, rows := readModelCallsState(t, f, sid)
	if !proto.Equal(before, sum) || !proto.Equal(ahead, readTurnScanState(t, f, sid)) || len(rows) != len(details) {
		t.Fatal("short refresh changed saved scan or calls")
	}
	for n, row := range details {
		if !proto.Equal(row, rows[n]) {
			t.Fatalf("short refresh changed request %d", n)
		}
	}
}
