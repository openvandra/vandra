package app

import (
	"context"
	"errors"
	"math"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/prices"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// modelAgent writes "model=<name>" when it changes model, as Codex does,
// and "use:<id>:<tokens>" for a request's usage, which names no model.
type modelAgent struct{ listAgent }

func (modelAgent) Project(line []byte) ([]*apppb.Item, error) {
	id, n, ok := useLine(line)
	if !ok {
		return nil, errSkippedLine
	}
	return []*apppb.Item{{Id: "usage:" + id, Kind: &apppb.Item_Usage{Usage: &apppb.Usage{Input: n}}}}, nil
}

func (modelAgent) Ledger(context.Context) ([]LedgerFile, error) { return nil, nil }

func (modelAgent) Meter() Meter { return &modelMeter{} }

type modelMeter struct{ model string }

func (m *modelMeter) State() []byte { return []byte(m.model) }
func (m *modelMeter) Resume(state []byte) error {
	m.model = string(state)
	return nil
}

func (m *modelMeter) Line(line []byte) []Usage {
	if name, ok := strings.CutPrefix(string(line), "model="); ok {
		m.model = name
		return nil
	}
	id, n, ok := useLine(line)
	if !ok {
		return nil
	}
	return []Usage{{ID: id, Provider: "anthropic", Model: m.model, Tokens: Tokens{Input: n}, Unpriced: id == "fast"}}
}

func useLine(line []byte) (string, int64, bool) {
	parts := strings.Split(string(line), ":")
	if len(parts) != 3 || parts[0] != "use" {
		return "", 0, false
	}
	n, err := strconv.ParseInt(parts[2], 10, 64)
	return parts[1], n, err == nil
}

var errSkippedLine = errors.New("not a usage line")

func TestUsageItemsSayTheirModelAndCost(t *testing.T) {
	a := modelAgent{listAgent{dir: t.TempDir()}}
	c, err := prices.FromModelsDev([]byte(`{"anthropic":{"models":{"claude-x":{"cost":{"input":2,"output":1}}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	tr := newTranscripts(sessionsOf(a), func() *prices.Prices { return prices.New(c) }, newFollower())
	lines := "model=claude-x\nuse:a:1000000\nmodel=unknown-model\nuse:b:5\nmodel=claude-x\nuse:fast:7\n"
	if err := os.WriteFile(a.Transcript(SessionRef{ID: sid}).Path, []byte(lines), 0o600); err != nil {
		t.Fatal(err)
	}
	page, err := tr.ReadLog(context.Background(), keywire.Peer{}, transcript(sid), 0, 100, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	var got []*apppb.Usage
	for _, e := range page.Entries {
		it := &apppb.Item{}
		if err := proto.Unmarshal(e, it); err != nil {
			t.Fatal(err)
		}
		got = append(got, it.GetUsage())
	}
	if len(got) != 3 {
		t.Fatalf("%d items", len(got))
	}
	if got[0].GetModel() != "claude-x" || !got[0].GetPriced() || math.Abs(got[0].GetCost()-2) > 1e-9 {
		t.Errorf("priced request: %v", got[0])
	}
	// A model the prices do not know, and a request billed another way,
	// say their model but no cost.
	if got[1].GetModel() != "unknown-model" || got[1].GetPriced() || got[1].GetCost() != 0 {
		t.Errorf("unknown model: %v", got[1])
	}
	if got[2].GetModel() != "claude-x" || got[2].GetPriced() {
		t.Errorf("billed another way: %v", got[2])
	}
	// Read again from the middle, the model is still known.
	page, _ = tr.ReadLog(context.Background(), keywire.Peer{}, transcript(sid), 2, 100, 1<<20)
	it := &apppb.Item{}
	if err := proto.Unmarshal(page.Entries[0], it); err != nil || it.GetUsage().GetModel() != "claude-x" {
		t.Fatalf("read from the middle: %v %v", it, err)
	}
}

// A turn's usage sums each request once, however often its transcript
// holds it.
func TestTurnUsageCountsEachRequestOnce(t *testing.T) {
	a := modelAgent{listAgent{dir: t.TempDir()}}
	c, err := prices.FromModelsDev([]byte(`{"anthropic":{"models":{"claude-x":{"cost":{"input":2,"output":1}}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	app := &App{transcripts: newTranscripts(sessionsOf(a), func() *prices.Prices { return prices.New(c) }, newFollower())}
	lines := "model=claude-x\nuse:a:1000000\nuse:a:1000000\nmodel=unknown-model\nuse:b:5\n"
	if err := os.WriteFile(a.Transcript(SessionRef{ID: sid}).Path, []byte(lines), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	page, err := app.transcripts.ReadLog(ctx, keywire.Peer{}, transcript(sid), 0, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	r := &apppb.Turn{Epoch: page.Epoch[:]}
	u := app.turnUsage(ctx, sid, r, page.Epoch[:], page.Head)
	if u.GetRequests() != 2 || u.GetInput() != 1000005 || math.Abs(u.GetCost()-2) > 1e-9 || u.GetUnpriced() != 1 ||
		strings.Join(u.GetModels(), ",") != "claude-x,unknown-model" {
		t.Fatalf("usage %v", u)
	}
	if u := app.turnUsage(ctx, sid, &apppb.Turn{Epoch: []byte{9}, Start: 1}, page.Epoch[:], page.Head); u != nil {
		t.Fatalf("under another epoch %v", u)
	}
}

// Usage within a turn this Node ran through an endpoint is priced at the
// endpoint's provider as the transcript is read, as Claude Code's through
// DeepSeek's Anthropic API at DeepSeek's prices; through one whose prices
// are not known, not at all; outside such turns, at the provider the agent
// reports.
func TestUsageIsPricedAtTheProviderOfItsTurn(t *testing.T) {
	a := modelAgent{listAgent{dir: t.TempDir()}}
	app := &App{transcripts: newTranscripts(sessionsOf(a), func() *prices.Prices { return prices.Embedded }, newFollower())}
	lines := "model=deepseek-v4-pro\nuse:a:1000000\nuse:b:1000000\nmodel=claude-opus-5-5\nuse:c:1000000\n"
	if err := os.WriteFile(a.Transcript(SessionRef{ID: sid}).Path, []byte(lines), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	read := func() state.LogPage {
		t.Helper()
		page, err := app.transcripts.ReadLog(ctx, keywire.Peer{}, transcript(sid), 0, 10, 1<<20)
		if err != nil || len(page.Entries) != 3 {
			t.Fatalf("%d items, %v", len(page.Entries), err)
		}
		return page
	}
	first := read()
	epoch := first.Epoch[:]
	one, two := uint64(1), uint64(2)
	app.transcripts.turns = func(_ context.Context, _ string, l *nodeTurnLog) error {
		l.node = map[string]nodeTurn{
			"1": {id: "1", epoch: epoch, end: &one, recorded: turnPrice{at: "deepseek"}},
			"2": {id: "2", epoch: epoch, start: 1, end: &two, provider: "relay", recorded: turnPrice{unpriced: true}},
		}
		return nil
	}
	page := read()
	var got []*apppb.Usage
	for _, b := range page.Entries {
		it := &apppb.Item{}
		if err := proto.Unmarshal(b, it); err != nil {
			t.Fatal(err)
		}
		got = append(got, it.GetUsage())
	}
	cost := func(provider, model string) float64 {
		m, ok := prices.Embedded.Lookup(provider, model)
		c, priced := m.Cost(prices.Tokens{Input: 1e6}, time.Time{})
		if !ok || !priced || c.USD <= 0 {
			t.Fatalf("%s/%s unpriced", provider, model)
		}
		return c.USD
	}
	deepseek, claude := cost("deepseek", "deepseek-v4-pro"), cost("anthropic", "claude-opus-5-5")
	if !got[0].GetPriced() || math.Abs(got[0].GetCost()-deepseek) > 1e-9 || got[1].GetPriced() ||
		!got[2].GetPriced() || math.Abs(got[2].GetCost()-claude) > 1e-9 {
		t.Fatalf("usage %v", got)
	}
	if u := app.turnUsage(ctx, sid, &apppb.Turn{Epoch: epoch}, epoch, page.Head); u.GetUnpriced() != 1 || math.Abs(u.GetCost()-deepseek-claude) > 1e-9 {
		t.Fatalf("turn usage %v", u)
	}
	// A reference set for the relay since prices the same turns, as read
	// again, as an estimate.
	book := newPriceBook(map[string]*apppb.Provider{"relay": relayAt(&apppb.PriceReference{By: &apppb.PriceReference_Publisher{Publisher: true}})}, nil)
	app.transcripts.book = func() *priceBook { return book }
	again := &apppb.Item{}
	if err := proto.Unmarshal(read().Entries[1], again); err != nil {
		t.Fatal(err)
	}
	if u := again.GetUsage(); !u.GetPriced() || !u.GetEstimated() || u.GetCost() <= 0 {
		t.Fatalf("usage through the relay now %v", u)
	}
}

// A prompt counts as recorded only for a user message at or after where
// its turn started.
func TestUserSinceAPlace(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		agent Agent
		lines string
		start uint64
		want  bool
	}{
		{modelAgent{listAgent{dir: t.TempDir()}}, "use:a:1\n", 0, false},
		{listAgent{dir: t.TempDir()}, "u1\nu2\n", 1, true},
		{listAgent{dir: t.TempDir()}, "u1\nu2\n", 2, false},
	} {
		tr := newTranscripts(sessionsOf(tc.agent), func() *prices.Prices { return prices.Embedded }, newFollower())
		if err := os.WriteFile(tc.agent.Transcript(SessionRef{ID: sid}).Path, []byte(tc.lines), 0o600); err != nil {
			t.Fatal(err)
		}
		page, err := tr.ReadLog(ctx, keywire.Peer{}, transcript(sid), 0, 0, 0)
		if err != nil {
			t.Fatal(err)
		}
		if got := tr.userSince(sid, page.Epoch[:], tc.start); got != tc.want {
			t.Errorf("%q from %d: %v", tc.lines, tc.start, got)
		}
	}
}
