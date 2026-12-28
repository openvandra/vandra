package app

import (
	"bytes"
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/prices"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	repriceRelayID = "relayaaaaaaaaaaaaaaaaaaaaa"
	otherSID       = "sessionbbbbbbbbbbbbbbbbbba"
)

// meteredGate wraps gate so transcript lines starting with "use\t" project
// usage items and report provider/through/model/tokens/window via Meter.
type meteredGate struct {
	*gate
	projected      *atomic.Int64
	otherProjected *atomic.Int64
}

func (g *meteredGate) Project(line []byte) ([]*apppb.Item, error) {
	if strings.Contains(string(line), "\tou1\t") {
		if g.otherProjected != nil {
			g.otherProjected.Add(1)
		}
	} else if g.projected != nil {
		g.projected.Add(1)
	}
	if u, ok := parseGateUse(line); ok {
		return []*apppb.Item{{
			Id:   "usage:" + u.ID,
			AtMs: u.At.UnixMilli(),
			Kind: &apppb.Item_Usage{Usage: &apppb.Usage{Input: u.Tokens.Input, Output: u.Tokens.Output}},
		}}, nil
	}
	return g.gate.Project(line)
}

func (g *meteredGate) Ledger(context.Context) ([]LedgerFile, error) { return nil, nil }
func (g *meteredGate) Meter() Meter                                 { return gateMeter{} }

type gateMeter struct{}

func (gateMeter) State() []byte       { return nil }
func (gateMeter) Resume([]byte) error { return nil }
func (gateMeter) Line(line []byte) []Usage {
	u, ok := parseGateUse(line)
	if !ok {
		return nil
	}
	return []Usage{u}
}

func parseGateUse(line []byte) (Usage, bool) {
	parts := strings.Split(string(line), "\t")
	if len(parts) != 7 || parts[0] != "use" {
		return Usage{}, false
	}
	in, err1 := strconv.ParseInt(parts[5], 10, 64)
	win, err2 := strconv.ParseInt(parts[6], 10, 64)
	if err1 != nil || err2 != nil {
		return Usage{}, false
	}
	return Usage{
		ID:       parts[1],
		At:       time.UnixMilli(1797775200000),
		Provider: parts[2],
		Through:  parts[3],
		Model:    parts[4],
		Tokens:   Tokens{Input: in, Output: 1000},
		Window:   win,
	}, true
}

func writeGateUse(t *testing.T, g *gate, s SessionRef, id, provider, through, model string, input, window int64) {
	t.Helper()
	f, err := os.OpenFile(g.TranscriptPath(s), os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	if _, err := fmt.Fprintf(f, "use\t%s\t%s\t%s\t%s\t%d\t%d\n", id, provider, through, model, input, window); err != nil {
		t.Fatal(err)
	}
}

func manualRelaySave(ref *apppb.PriceReference) *apppb.SaveProvider {
	return &apppb.SaveProvider{
		Id:   repriceRelayID,
		Name: "Acme Relay",
		Kind: apppb.ProviderKind_PROVIDER_KIND_ENDPOINT,
		Target: &apppb.ProviderTarget{Target: &apppb.ProviderTarget_Manual{Manual: &apppb.ManualTarget{
			BaseUrl:        "https://relay.example/v1",
			Mode:           apppb.BaseMode_BASE_MODE_EXACT,
			PriceReference: ref,
		}}},
		Dialects:  []string{dMessages, dResponses},
		ModelMode: apppb.ProviderModelMode_PROVIDER_MODEL_MODE_PICKED,
		Models: map[string]*apppb.ModelIds{
			dMessages:  {Ids: []string{"gpt-5.3-codex", "claude-sonnet-5-5"}},
			dResponses: {Ids: []string{"gpt-5.3-codex", "claude-sonnet-5-5"}},
		},
		NoKey: true,
	}
}

func readModelCallsState(t *testing.T, f *fixture, session string) (*apppb.ModelCalls, map[int64]*apppb.ModelCall) {
	t.Helper()
	var sum *apppb.ModelCalls
	rows := map[int64]*apppb.ModelCall{}
	for after := uint64(0); ; {
		page, err := f.srv.Read(f.ctx, modelCallsOf(session), after, 256, 4<<20)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range page.Rows {
			after = e.Version
			if e.Deleted {
				continue
			}
			if e.ID == modelCallsSum {
				s := &apppb.ModelCalls{}
				if err := proto.Unmarshal(e.Data, s); err != nil {
					t.Fatal(err)
				}
				sum = s
				continue
			}
			c := &apppb.ModelCall{}
			if err := proto.Unmarshal(e.Data, c); err != nil {
				t.Fatal(err)
			}
			rows[c.GetN()] = c
		}
		if !page.More {
			return sum, rows
		}
	}
}

func readTurnScanState(t *testing.T, f *fixture, session string) *apppb.TurnScan {
	t.Helper()
	var st apppb.TurnScan
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		b, ok, err := tx.Get(turnScans, session)
		if err != nil || !ok {
			return err
		}
		return proto.Unmarshal(b, &st)
	}); err != nil {
		t.Fatal(err)
	}
	return &st
}

func readAllTurns(t *testing.T, f *fixture, session string) map[string]*apppb.Turn {
	t.Helper()
	out := map[string]*apppb.Turn{}
	for after := uint64(0); ; {
		page, err := f.srv.Read(f.ctx, turnsOf(session), after, 256, 4<<20)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range page.Rows {
			after = e.Version
			if e.Deleted {
				continue
			}
			r := &apppb.Turn{}
			if err := proto.Unmarshal(e.Data, r); err != nil {
				t.Fatal(err)
			}
			out[e.ID] = r
		}
		if !page.More {
			return out
		}
	}
}

func awaitModelCalls(t *testing.T, f *fixture, session string, want func(*apppb.ModelCalls, map[int64]*apppb.ModelCall) bool) (*apppb.ModelCalls, map[int64]*apppb.ModelCall) {
	t.Helper()
	deadline := time.Now().Add(4 * time.Second)
	for {
		sum, rows := readModelCallsState(t, f, session)
		if sum != nil && want(sum, rows) {
			return sum, rows
		}
		if time.Now().After(deadline) {
			t.Fatalf("model-calls/%s timed out: sum=%v rows=%d", session, sum, len(rows))
		}
		f.app.pokeScan()
		time.Sleep(20 * time.Millisecond)
	}
}

func expectedCost(t *testing.T, provider, model string, input int64) float64 {
	t.Helper()
	m, ok := prices.Embedded.Lookup(provider, model)
	if !ok {
		t.Fatalf("%s/%s not in embedded prices", provider, model)
	}
	c, ok := m.Cost(prices.Tokens{Input: input, Output: 1000}, time.UnixMilli(1797775200000))
	if !ok {
		t.Fatalf("%s/%s cost unpriced", provider, model)
	}
	return c.USD
}

// Repricing an already-scanned session after adding, modifying, or removing
// manual endpoint reference prices or PriceReferences updates model-calls
// without new messages, stays consistent across reopen and restart, keeps
// turn ownership intact, avoids duplicates, and skips unrelated sessions.
func TestModelCallsRepriceOnReferenceChangesAndRestart(t *testing.T) {
	startsProcesses(t)
	secrets := filepath.Join(t.TempDir(), "secrets")
	cache := newMemTranscripts()
	projected := &atomic.Int64{}
	otherProjected := &atomic.Int64{}
	f := newFixtureWith(t, func(g *gate) Agent {
		return &meteredGate{gate: g, projected: projected, otherProjected: otherProjected}
	}, func(a *App) {
		a.Secrets = secrets
		a.TranscriptIndex = cache
	})
	restart := func() {
		f.stop()
		f.app = New(f.offered)
		f.app.Secrets = secrets
		f.app.TranscriptIndex = cache
		f.srv = openState(f.app, f.store)
		f.start()
	}

	// Register manual endpoint without a reference price first.
	f.must("provider.save", manualRelaySave(nil))

	// Create sid with a Node-run turn, plus an external turn with 3 distinct
	// requests (and 1 duplicate usage id) through relay, acme-proxy, anthropic.
	create(f)
	f.must("session.send", send("node prompt"))
	f.started("node prompt")
	f.agent.release <- nil
	f.waitIdle(sid)

	ref := SessionRef{ID: sid}
	if err := f.agent.write(ref, "user", "ext-u1", "from outside"); err != nil {
		t.Fatal(err)
	}
	if err := f.agent.write(ref, "agent", "ext-a1", "working"); err != nil {
		t.Fatal(err)
	}
	writeGateUse(t, f.agent, ref, "r-relay", "vandra-"+repriceRelayID, repriceRelayID, "gpt-5.3-codex", 1_000_000, 200000)
	// Duplicate of r-relay must not double-count on initial scan or reprice.
	writeGateUse(t, f.agent, ref, "r-relay", "vandra-"+repriceRelayID, repriceRelayID, "gpt-5.3-codex", 1_000_000, 200000)
	writeGateUse(t, f.agent, ref, "r-proxy", "acme-proxy", "", "gpt-5.3-codex", 1_000_000, 128000)
	writeGateUse(t, f.agent, ref, "r-direct", "anthropic", "", "claude-sonnet-5-5", 1_000_000, 200000)

	// Create an unrelated text-only session (no model calls).
	f.must("session.create", &apppb.CreateSession{Id: otherSID, Agent: "gate", Cwd: t.TempDir()})
	if err := f.agent.write(SessionRef{ID: otherSID}, "user", "ou1", "hello"); err != nil {
		t.Fatal(err)
	}

	// Open sid (reads through cache) and wait for initial scan before references.
	if _, err := f.app.transcripts.ReadLog(f.ctx, keywire.Peer{}, transcript(sid), 0, 100, 1<<20); err != nil {
		t.Fatal(err)
	}
	directCost := expectedCost(t, "anthropic", "claude-sonnet-5-5", 1_000_000)
	codexCost := expectedCost(t, "openai", "gpt-5.3-codex", 1_000_000)

	sum0, rows0 := awaitModelCalls(t, f, sid, func(s *apppb.ModelCalls, r map[int64]*apppb.ModelCall) bool {
		return s.GetUsage().GetRequests() == 3 && len(r) == 3
	})
	if u := sum0.GetUsage(); u.GetUnpriced() != 2 || u.GetWhy().GetEndpoint() != 1 || u.GetEstimated() != 0 || math.Abs(u.GetCost()-directCost) > 1e-6 {
		t.Fatalf("initial model-calls = %v, want cost %.6f unpriced 2 endpoint 1", u, directCost)
	}
	if rows0[1].GetUsage().GetWindow() != 200000 || rows0[2].GetUsage().GetWindow() != 128000 {
		t.Fatalf("windows lost: row1=%d row2=%d", rows0[1].GetUsage().GetWindow(), rows0[2].GetUsage().GetWindow())
	}

	turnsBefore := readAllTurns(t, f, sid)
	scanBefore := readTurnScanState(t, f, sid)
	assertTurnsPreserved := func(step string) {
		t.Helper()
		turnsNow := readAllTurns(t, f, sid)
		if len(turnsNow) != len(turnsBefore) {
			t.Fatalf("%s: turn count changed %d -> %d", step, len(turnsBefore), len(turnsNow))
		}
		for id, want := range turnsBefore {
			if !proto.Equal(turnsNow[id], want) {
				t.Fatalf("%s: turn %s changed:\ngot  %v\nwant %v", step, id, turnsNow[id], want)
			}
		}
		scanNow := readTurnScanState(t, f, sid)
		if scanNow.GetScanned() != scanBefore.GetScanned() || scanNow.GetOwner() != scanBefore.GetOwner() {
			t.Fatalf("%s: scan state changed scanned %d->%d owner %q->%q", step, scanBefore.GetScanned(), scanNow.GetScanned(), scanBefore.GetOwner(), scanNow.GetOwner())
		}
	}

	// 1. Add manual endpoint reference (By model publisher) — NO new messages.
	f.must("provider.save", manualRelaySave(&apppb.PriceReference{By: &apppb.PriceReference_Publisher{Publisher: true}}))
	sum1, rows1 := awaitModelCalls(t, f, sid, func(s *apppb.ModelCalls, _ map[int64]*apppb.ModelCall) bool {
		return s.GetUsage().GetUnpriced() == 1 && s.GetUsage().GetEstimated() > 0
	})
	if u := sum1.GetUsage(); u.GetRequests() != 3 || len(rows1) != 3 || u.GetWhy().GetEndpoint() != 0 ||
		math.Abs(u.GetCost()-(directCost+codexCost)) > 1e-6 || math.Abs(u.GetEstimated()-codexCost) > 1e-6 {
		t.Fatalf("after manual ref add: %v (rows=%d)", u, len(rows1))
	}
	if !rows1[1].GetUsage().GetPriced() || !rows1[1].GetUsage().GetEstimated() {
		t.Fatalf("row 1 after manual ref add: %v", rows1[1])
	}
	assertTurnsPreserved("after manual ref add")

	// 2. Modify manual endpoint reference (Catalog: anthropic — gpt-5.3-codex not there -> unpriced as model).
	f.must("provider.save", manualRelaySave(&apppb.PriceReference{By: &apppb.PriceReference_Catalog{Catalog: "anthropic"}}))
	sum2, rows2 := awaitModelCalls(t, f, sid, func(s *apppb.ModelCalls, _ map[int64]*apppb.ModelCall) bool {
		return s.GetUsage().GetUnpriced() == 2 && s.GetUsage().GetWhy().GetEndpoint() == 0
	})
	if u := sum2.GetUsage(); u.GetRequests() != 3 || len(rows2) != 3 || u.GetEstimated() != 0 || math.Abs(u.GetCost()-directCost) > 1e-6 {
		t.Fatalf("after manual ref edit to anthropic: %v", u)
	}
	if rows2[1].GetUsage().GetUnpriced() != apppb.UnpricedReason_UNPRICED_REASON_MODEL {
		t.Fatalf("row 1 unpriced reason = %v, want MODEL", rows2[1].GetUsage().GetUnpriced())
	}
	// Restore manual endpoint reference to Catalog: openai.
	f.must("provider.save", manualRelaySave(&apppb.PriceReference{By: &apppb.PriceReference_Catalog{Catalog: "openai"}}))
	awaitModelCalls(t, f, sid, func(s *apppb.ModelCalls, _ map[int64]*apppb.ModelCall) bool {
		return s.GetUsage().GetUnpriced() == 1 && math.Abs(s.GetUsage().GetEstimated()-codexCost) < 1e-6
	})

	// 3. Add PriceReferences (acme-proxy -> openai).
	f.must("node.setPriceReference", &apppb.SetPriceReference{
		Provider:  "acme-proxy",
		Reference: &apppb.PriceReference{By: &apppb.PriceReference_Catalog{Catalog: "openai"}},
	})
	sum3, rows3 := awaitModelCalls(t, f, sid, func(s *apppb.ModelCalls, _ map[int64]*apppb.ModelCall) bool {
		return s.GetUsage().GetUnpriced() == 0
	})
	if u := sum3.GetUsage(); u.GetRequests() != 3 || len(rows3) != 3 ||
		math.Abs(u.GetCost()-(directCost+2*codexCost)) > 1e-6 || math.Abs(u.GetEstimated()-2*codexCost) > 1e-6 {
		t.Fatalf("after PriceReferences add: %v", u)
	}
	assertTurnsPreserved("after PriceReferences add")

	// 4. Modify PriceReferences (acme-proxy -> anthropic -> unpriced as model).
	f.must("node.setPriceReference", &apppb.SetPriceReference{
		Provider:  "acme-proxy",
		Reference: &apppb.PriceReference{By: &apppb.PriceReference_Catalog{Catalog: "anthropic"}},
	})
	awaitModelCalls(t, f, sid, func(s *apppb.ModelCalls, _ map[int64]*apppb.ModelCall) bool {
		return s.GetUsage().GetUnpriced() == 1 && math.Abs(s.GetUsage().GetEstimated()-codexCost) < 1e-6
	})

	// 5. Delete PriceReferences & remove manual endpoint reference -> back to initial state.
	f.must("node.setPriceReference", &apppb.SetPriceReference{Provider: "acme-proxy"})
	f.must("provider.save", manualRelaySave(nil))
	sum5, rows5 := awaitModelCalls(t, f, sid, func(s *apppb.ModelCalls, _ map[int64]*apppb.ModelCall) bool {
		return s.GetUsage().GetUnpriced() == 2 && s.GetUsage().GetWhy().GetEndpoint() == 1
	})
	if u := sum5.GetUsage(); u.GetRequests() != 3 || len(rows5) != 3 || u.GetEstimated() != 0 || math.Abs(u.GetCost()-directCost) > 1e-6 {
		t.Fatalf("after removing references: %v", u)
	}
	assertTurnsPreserved("after removing references")

	// 6. Set both references again, reopen (evict transcript index), and restart Node.
	f.must("provider.save", manualRelaySave(&apppb.PriceReference{By: &apppb.PriceReference_Publisher{Publisher: true}}))
	f.must("node.setPriceReference", &apppb.SetPriceReference{
		Provider:  "acme-proxy",
		Reference: &apppb.PriceReference{By: &apppb.PriceReference_Catalog{Catalog: "openai"}},
	})
	awaitModelCalls(t, f, sid, func(s *apppb.ModelCalls, _ map[int64]*apppb.ModelCall) bool {
		return s.GetUsage().GetUnpriced() == 0 && math.Abs(s.GetUsage().GetEstimated()-2*codexCost) < 1e-6
	})
	f.app.transcripts.forget(sid)
	if _, err := f.app.transcripts.ReadLog(f.ctx, keywire.Peer{}, transcript(sid), 0, 100, 1<<20); err != nil {
		t.Fatal(err)
	}

	restart()
	if err := f.app.transcripts.warm(f.ctx, sid); err != nil {
		t.Fatal(err)
	}
	projected.Store(0)
	f.app.pokeScan()
	time.Sleep(150 * time.Millisecond)
	if n := projected.Load(); n != 0 {
		t.Fatalf("unchanged pricing after restart projected %d lines, want 0", n)
	}
	sumRestart, rowsRestart := readModelCallsState(t, f, sid)
	if u := sumRestart.GetUsage(); u.GetRequests() != 3 || len(rowsRestart) != 3 || u.GetUnpriced() != 0 ||
		math.Abs(u.GetCost()-(directCost+2*codexCost)) > 1e-6 {
		t.Fatalf("after restart: %v (rows=%d)", u, len(rowsRestart))
	}

	// 7. Forget sid, change pricing while sid is not open, then reopen sid -> reprices cleanly.
	f.app.transcripts.forget(sid)
	otherProjected.Store(0)
	f.must("node.setPriceReference", &apppb.SetPriceReference{Provider: "acme-proxy"})
	f.app.pokeScan()
	time.Sleep(150 * time.Millisecond)
	// Text-only otherSID (0 model calls) must not be re-read on pricing changes.
	if n := otherProjected.Load(); n != 0 {
		t.Fatalf("unrelated text-only session projected %d lines on pricing change, want 0", n)
	}
	if sumOther, rowsOther := readModelCallsState(t, f, otherSID); sumOther.GetUsage().GetRequests() != 0 || len(rowsOther) != 0 {
		t.Fatalf("unrelated session gained model calls: sum=%v rows=%d", sumOther, len(rowsOther))
	}
	if _, err := f.app.transcripts.ReadLog(f.ctx, keywire.Peer{}, transcript(sid), 0, 100, 1<<20); err != nil {
		t.Fatal(err)
	}
	sumReopen, rowsReopen := awaitModelCalls(t, f, sid, func(s *apppb.ModelCalls, _ map[int64]*apppb.ModelCall) bool {
		return s.GetUsage().GetUnpriced() == 1 && math.Abs(s.GetUsage().GetEstimated()-codexCost) < 1e-6
	})
	if sumReopen.GetUsage().GetRequests() != 3 || len(rowsReopen) != 3 {
		t.Fatalf("after reopen repricing: %v (rows=%d)", sumReopen, len(rowsReopen))
	}
	assertTurnsPreserved("after reopen and restart")
}

// Historical model-calls persisted before TurnScan recorded pricing (such as
// stale 597210bb data) are rebuilt automatically on upgrade without new
// messages, preserving turn ownership and request counts.
func TestHistoricalModelCallsRebuildOnUpgrade(t *testing.T) {
	startsProcesses(t)
	secrets := filepath.Join(t.TempDir(), "secrets")
	cache := newMemTranscripts()
	projected := &atomic.Int64{}
	otherProjected := &atomic.Int64{}
	f := newFixtureWith(t, func(g *gate) Agent {
		return &meteredGate{gate: g, projected: projected, otherProjected: otherProjected}
	}, func(a *App) {
		a.Secrets = secrets
		a.TranscriptIndex = cache
	})
	f.must("provider.save", manualRelaySave(&apppb.PriceReference{By: &apppb.PriceReference_Publisher{Publisher: true}}))
	create(f)
	ref := SessionRef{ID: sid}
	if err := f.agent.write(ref, "user", "u1", "hi"); err != nil {
		t.Fatal(err)
	}
	writeGateUse(t, f.agent, ref, "r-relay", "vandra-"+repriceRelayID, repriceRelayID, "gpt-5.3-codex", 1_000_000, 200000)
	writeGateUse(t, f.agent, ref, "r-direct", "anthropic", "", "claude-sonnet-5-5", 1_000_000, 200000)

	// Index once to obtain the exact epoch & head, then stop and plant a legacy
	// TurnScan (no pricing stamp) + stale model-calls (as 597210bb left behind).
	page, err := f.app.transcripts.ReadLog(f.ctx, keywire.Peer{}, transcript(sid), 0, 100, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	f.stop()

	directCost := expectedCost(t, "anthropic", "claude-sonnet-5-5", 1_000_000)
	codexCost := expectedCost(t, "openai", "gpt-5.3-codex", 1_000_000)
	legacyTurn := &apppb.Turn{Id: externalID(0), Epoch: page.Epoch[:], Start: 0, External: true}
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		if err := saveTurn(tx, sid, legacyTurn); err != nil {
			return err
		}
		if err := saveScan(tx, sid, &apppb.TurnScan{
			Epoch:   page.Epoch[:],
			Scanned: page.Head,
			Owner:   legacyTurn.GetId(),
		}); err != nil {
			return err
		}
		stale := &apppb.ModelCalls{Usage: &apppb.TurnUsage{Requests: 2, Cost: directCost, Unpriced: 1}}
		if err := putProto(tx, modelCallsOf(sid), modelCallsSum, stale); err != nil {
			return err
		}
		if err := putProto(tx, modelCallsOf(sid), turnID(1), &apppb.ModelCall{
			N: 1, Key: seenKey("", "usage:r-relay"),
			Usage: &apppb.Usage{Model: "gpt-5.3-codex", Priced: false, Unpriced: apppb.UnpricedReason_UNPRICED_REASON_MODEL},
		}); err != nil {
			return err
		}
		return putProto(tx, modelCallsOf(sid), turnID(2), &apppb.ModelCall{
			N: 2, Key: seenKey("", "usage:r-direct"),
			Usage: &apppb.Usage{Model: "claude-sonnet-5-5", Priced: true, Cost: directCost},
		})
	}); err != nil {
		t.Fatal(err)
	}

	// Start upgraded Node and open sid (no new messages).
	f.app = New(f.offered)
	f.app.Secrets = secrets
	f.app.TranscriptIndex = cache
	f.srv = openState(f.app, f.store)
	f.start()

	if _, err := f.app.transcripts.ReadLog(f.ctx, keywire.Peer{}, transcript(sid), 0, 100, 1<<20); err != nil {
		t.Fatal(err)
	}
	sum, rows := awaitModelCalls(t, f, sid, func(s *apppb.ModelCalls, _ map[int64]*apppb.ModelCall) bool {
		return s.GetUsage().GetUnpriced() == 0 && s.GetUsage().GetEstimated() > 0
	})
	if u := sum.GetUsage(); u.GetRequests() != 2 || len(rows) != 2 ||
		math.Abs(u.GetCost()-(directCost+codexCost)) > 1e-6 || math.Abs(u.GetEstimated()-codexCost) > 1e-6 {
		t.Fatalf("upgraded model-calls = %v (rows=%d)", u, len(rows))
	}
	if !rows[1].GetUsage().GetPriced() || !rows[1].GetUsage().GetEstimated() {
		t.Fatalf("upgraded row 1 = %v", rows[1])
	}
	turns := readAllTurns(t, f, sid)
	if len(turns) != 1 || !proto.Equal(turns[legacyTurn.GetId()], legacyTurn) {
		t.Fatalf("legacy turn modified on upgrade rebuild: %v", turns)
	}
}

// Repricing a session with more than maxModelCalls requests (and unscanned
// tail items) keeps the exact total sum, preserves only the latest
// maxModelCalls rows without duplicates or stale rows, and finishes scanning.
func TestModelCallsRepriceRespectsBoundAndPartialScan(t *testing.T) {
	startsProcesses(t)
	f := newFixtureWith(t, func(g *gate) Agent { return &meteredGate{gate: g} })
	create(f)
	f.stop()
	tr := f.app.transcripts
	ref := SessionRef{ID: sid}
	if err := f.agent.write(ref, "user", "u0", "start"); err != nil {
		t.Fatal(err)
	}
	const totalFirst = scanPages*scanPage + 8
	const extra = 5
	appendUses := func(start, count int) {
		for i := range count {
			writeGateUse(t, f.agent, ref, fmt.Sprintf("r-%04d", start+i), "vandra-relay", "relay", "claude-x", 1000, 200000)
		}
		if err := tr.warm(f.ctx, sid); err != nil {
			t.Fatal(err)
		}
	}
	kept := map[string]*scanning{}
	pass := func(snapshot priceSnapshot) {
		t.Helper()
		if err := f.app.scanTurns(f.ctx, sid, tr.heads()[sid], snapshot, kept); err != nil {
			t.Fatal(err)
		}
	}
	c, err := prices.FromModelsDev([]byte(`{"anthropic":{"models":{"claude-x":{"cost":{"input":2,"output":1}}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	catalog := prices.New(c)
	old := priceSnapshot{catalog: catalog, book: newPriceBook(map[string]*apppb.Provider{"relay": relayAt(nil)}, nil)}
	reference := &apppb.PriceReference{By: &apppb.PriceReference_Catalog{Catalog: "anthropic"}}
	next := priceSnapshot{catalog: catalog, book: newPriceBook(map[string]*apppb.Provider{"relay": relayAt(reference)}, nil)}

	// A concurrent refresh published different prices after the scan took its snapshot.
	appendUses(0, totalFirst)
	f.app.prices.Store(catalog)
	f.app.priceBook.Store(next.book)
	pass(old)
	pass(old)
	before, _ := readModelCallsState(t, f, sid)
	if before.GetUsage().GetWhy().GetEndpoint() != totalFirst {
		t.Fatalf("initial prices mixed: %v", before)
	}

	appendUses(totalFirst, extra)
	f.app.priceBook.Store(old.book)
	pass(next)
	partial, _ := readModelCallsState(t, f, sid)
	if !proto.Equal(partial, before) || !bytes.Equal(readTurnScanState(t, f, sid).GetPricing(), old.sum()) {
		t.Fatal("published a partial reprice")
	}
	f.app.priceBook.Store(next.book)
	f.app.prices.Store(prices.Embedded)
	pass(next)
	wantN := int64(totalFirst + extra)
	const oneCost = 0.003
	sum, rows := readModelCallsState(t, f, sid)
	if sum.GetUsage().GetRequests() != wantN || sum.GetUsage().GetUnpriced() != 0 || len(rows) != maxModelCalls ||
		!bytes.Equal(readTurnScanState(t, f, sid).GetPricing(), next.sum()) {
		t.Fatalf("incomplete reprice: %v (%d rows)", sum, len(rows))
	}
	if u := sum.GetUsage(); math.Abs(u.GetCost()-float64(wantN)*oneCost) > 1e-6 || math.Abs(u.GetEstimated()-float64(wantN)*oneCost) > 1e-6 {
		t.Fatalf("bounded reprice sum = %v, want %.6f", u, float64(wantN)*oneCost)
	}
	if rows[wantN-int64(maxModelCalls)] != nil || rows[wantN-int64(maxModelCalls)+1] == nil || rows[wantN] == nil {
		t.Fatalf("bounded rows unexpected: have %d rows", len(rows))
	}
}
