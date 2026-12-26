package app

import (
	"bytes"
	"cmp"
	"context"
	"encoding/gob"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/prices"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// meterAgent records usage as JSON lines in <dir>/<native>.jsonl, and its
// subagents' in <dir>/<native>.sub.jsonl.
type meterAgent struct {
	listAgent
	fail bool
}

type meterLine struct {
	ID    string `json:"id,omitempty"`
	At    int64  `json:"at"`
	Model string `json:"model"`
	Cwd   string `json:"cwd,omitempty"`
	In    int64  `json:"in,omitempty"`
	Read  int64  `json:"read,omitempty"`
	Out   int64  `json:"out,omitempty"`
	Fast  bool   `json:"fast,omitempty"`
	// Provider is the provider the agent names, "anthropic" if none;
	// Through the Vandra provider its record names.
	Provider string `json:"provider,omitempty"`
	Through  string `json:"through,omitempty"`
	// Unstated is written to the cache for a lifetime not said.
	Unstated int64 `json:"unstated,omitempty"`
	// Compacted is a compaction rather than a request.
	Compacted bool `json:"compacted,omitempty"`
}

func (a *meterAgent) Ledger(context.Context) ([]LedgerFile, error) {
	if a.fail {
		return nil, errors.New("cannot list")
	}
	paths, _ := filepath.Glob(filepath.Join(a.dir, "*.jsonl"))
	var out []LedgerFile
	for _, p := range paths {
		name := strings.TrimSuffix(filepath.Base(p), ".jsonl")
		native, sub := strings.CutSuffix(name, ".sub")
		out = append(out, LedgerFile{Path: p, Native: native, Main: !sub})
	}
	return out, nil
}

func (a *meterAgent) Meter() Meter { return meterFunc(meterLineOf) }

type meterFunc func([]byte) []Usage

func (f meterFunc) Line(b []byte) []Usage { return f(b) }
func (meterFunc) State() []byte           { return nil }
func (meterFunc) Resume([]byte) error     { return nil }

func meterLineOf(b []byte) []Usage {
	var l meterLine
	if json.Unmarshal(b, &l) != nil {
		return nil
	}
	if l.Compacted {
		return []Usage{{At: time.Unix(l.At, 0), Compacted: true}}
	}
	return []Usage{{
		ID: l.ID, At: time.Unix(l.At, 0), Provider: cmp.Or(l.Provider, "anthropic"), Through: l.Through, Model: l.Model, Cwd: l.Cwd,
		Tokens: Tokens{Input: l.In, CacheRead: l.Read, Output: l.Out, CacheWriteUnstated: l.Unstated}, Unpriced: l.Fast,
	}}
}

type ledgerFixture struct {
	t     *testing.T
	agent *meterAgent
	store *state.MemStore
	app   *App
	l     *ledger
}

func newLedgerFixture(t *testing.T) *ledgerFixture {
	store := memStore()
	ag := &meterAgent{listAgent: listAgent{dir: t.TempDir()}}
	a := New(Offered{ID: "m", Name: "M", Agent: ag})
	openState(a, store)
	return &ledgerFixture{t: t, agent: ag, store: store, app: a, l: newLedger()}
}

func (f *ledgerFixture) write(name string, lines ...meterLine) {
	f.t.Helper()
	file, err := os.OpenFile(filepath.Join(f.agent.dir, name+".jsonl"), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		f.t.Fatal(err)
	}
	defer func() { _ = file.Close() }()
	for _, l := range lines {
		b, _ := json.Marshal(l)
		if _, err := file.Write(append(b, '\n')); err != nil {
			f.t.Fatal(err)
		}
	}
}

func (f *ledgerFixture) pass() {
	f.t.Helper()
	if err := f.l.pass(context.Background(), f.app); err != nil {
		f.t.Fatal(err)
	}
}

func (f *ledgerFixture) session(native string) *apppb.SessionUsage {
	f.t.Helper()
	page, err := f.app.srv.Read(context.Background(), usage, 0, 1000, 1<<20)
	if err != nil {
		f.t.Fatal(err)
	}
	for _, e := range page.Rows {
		if e.ID == pastID("m", native) && !e.Deleted {
			s := &apppb.SessionUsage{}
			if err := proto.Unmarshal(e.Data, s); err != nil {
				f.t.Fatal(err)
			}
			return s
		}
	}
	return nil
}

func (f *ledgerFixture) hours() []*apppb.HourUsage {
	f.t.Helper()
	page, err := f.app.srv.Read(context.Background(), usageHours, 0, 1000, 1<<20)
	if err != nil {
		f.t.Fatal(err)
	}
	var out []*apppb.HourUsage
	for _, e := range page.Rows {
		if !e.Deleted {
			h := &apppb.HourUsage{}
			if err := proto.Unmarshal(e.Data, h); err != nil {
				f.t.Fatal(err)
			}
			out = append(out, h)
		}
	}
	return out
}

func showModels(s *apppb.SessionUsage) string {
	var out []string
	for _, m := range s.GetModels() {
		t := m.GetTokens()
		out = append(out, fmt.Sprintf("%s:%d:%d/%d/%d/%d:%.6f:%d", m.GetModel(), m.GetRequests(),
			t.GetInput(), t.GetCacheRead(), t.GetCacheWrite(), t.GetOutput(), m.GetCost(), m.GetUnpriced()))
	}
	return strings.Join(out, " ")
}

// A model priced in the snapshot.
const priced = "claude-sonnet-5-5"

var now = time.Now().Unix()

func TestLedgerSumsSessionsAndFollowsTheirGrowth(t *testing.T) {
	f := newLedgerFixture(t)
	f.write("s1",
		meterLine{ID: "r1", At: now - 60, Model: priced, Cwd: "/p", In: 1000, Read: 4000, Out: 100},
		meterLine{ID: "r1", At: now - 60, Model: priced, Cwd: "/p", In: 1000, Read: 4000, Out: 100}, // the same request again
	)
	f.write("s1.sub", meterLine{ID: "r2", At: now, Model: "unknown-model", Cwd: "/p", In: 1 << 20})
	f.pass()
	s := f.session("s1")
	if s.GetCwd() != "/p" || s.GetModel() != priced || s.GetContext() != 5000 || s.GetWindow() == 0 {
		t.Fatalf("session: %v", s)
	}
	var listed apppb.ListedSession
	data, err := proto.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	addContext(&listed, data, 0)
	if listed.GetContextTokens() != 5000 || listed.ContextWindow != nil || listed.ContextPercent != nil {
		t.Fatalf("estimated window exposed: %v", &listed)
	}
	// The subagent's request counts, but not as the session's context.
	got := showModels(s)
	if !strings.HasPrefix(got, priced+":1:1000/4000/0/100:") || !strings.HasSuffix(got, "unknown-model:1:1048576/0/0/0:0.000000:1") {
		t.Fatalf("models: %s", got)
	}
	cost := s.GetModels()[0].GetCost()
	if cost <= 0 {
		t.Fatalf("cost %v", cost)
	}

	f.write("s1", meterLine{ID: "r3", At: now, Model: priced, In: 10, Out: 1})
	f.pass()
	s = f.session("s1")
	if m := s.GetModels()[0]; m.GetRequests() != 2 || m.GetTokens().GetInput() != 1010 || m.GetCost() <= cost {
		t.Fatalf("after growing: %s", showModels(s))
	}
	if s.GetContext() != 10 {
		t.Fatalf("context %d, want the latest request's", s.GetContext())
	}
}

// A compaction leaves how full the context is unknown, not at the size
// it had before, until the next request says; it is no request itself.
func TestLedgerForgetsTheContextACompactionReplaced(t *testing.T) {
	f := newLedgerFixture(t)
	f.write("s1", meterLine{ID: "r1", At: now - 60, Model: priced, In: 150000},
		meterLine{At: now - 30, Compacted: true})
	f.pass()
	s := f.session("s1")
	if s.GetContext() != 0 || s.GetModels()[0].GetRequests() != 1 {
		t.Fatalf("after compacting: context %d, %s", s.GetContext(), showModels(s))
	}
	f.write("s1", meterLine{ID: "r2", At: now, Model: priced, In: 20000})
	f.pass()
	if s = f.session("s1"); s.GetContext() != 20000 {
		t.Fatalf("after the next request: context %d", s.GetContext())
	}
}

func TestLedgerCountsAForksCopyOnce(t *testing.T) {
	f := newLedgerFixture(t)
	line := meterLine{ID: "r1", At: now, Model: priced, In: 5}
	f.write("original", line)
	f.write("fork", line, meterLine{ID: "r2", At: now, Model: priced, In: 7})
	f.pass()
	total := int64(0)
	for _, n := range []string{"original", "fork"} {
		for _, m := range f.session(n).GetModels() {
			total += m.GetTokens().GetInput()
		}
	}
	if total != 12 {
		t.Fatalf("input %d, want 12", total)
	}
}

func TestLedgerSumsAgainWhenAFileIsRewritten(t *testing.T) {
	f := newLedgerFixture(t)
	f.write("s1", meterLine{ID: "r1", At: now, Model: priced, In: 5}, meterLine{ID: "r2", At: now, Model: priced, In: 5})
	f.write("s2", meterLine{ID: "r3", At: now, Model: priced, In: 1})
	f.pass()
	if err := os.WriteFile(filepath.Join(f.agent.dir, "s1.jsonl"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	f.write("s1", meterLine{ID: "r9", At: now, Model: priced, In: 3})
	f.pass()
	if in := f.session("s1").GetModels()[0].GetTokens().GetInput(); in != 3 {
		t.Fatalf("rewritten session's input %d", in)
	}
	if in := f.session("s2").GetModels()[0].GetTokens().GetInput(); in != 1 {
		t.Fatalf("other session's input %d", in)
	}
	if err := os.Remove(filepath.Join(f.agent.dir, "s2.jsonl")); err != nil {
		t.Fatal(err)
	}
	f.pass()
	if f.session("s2") != nil {
		t.Fatal("a session whose file is gone keeps its usage")
	}
}

func TestLedgerKeepsWhatAnAgentFailsToList(t *testing.T) {
	f := newLedgerFixture(t)
	f.write("s1", meterLine{ID: "r1", At: now, Model: priced, In: 5})
	f.pass()
	f.agent.fail = true
	f.pass()
	if f.session("s1") == nil {
		t.Fatal("usage dropped when its agent failed to list its files")
	}
}

func TestLedgerSumsByHourAndLeavesOutTheUnpriced(t *testing.T) {
	f := newLedgerFixture(t)
	hour := time.Now().Truncate(time.Hour)
	f.write("s1",
		meterLine{ID: "a", At: hour.Unix() + 1, Model: priced, Cwd: "/p", In: 1e6},
		meterLine{ID: "b", At: hour.Unix() + 2, Model: priced, Cwd: "/p", In: 1e6, Fast: true},
		meterLine{ID: "c", At: hour.Unix() - 1, Model: priced, Cwd: "/p", In: 1},
		meterLine{ID: "old", At: hour.AddDate(0, 0, -hourDays-1).Unix(), Model: priced, Cwd: "/p", In: 1},
	)
	f.pass()
	hs := f.hours()
	if len(hs) != 2 {
		t.Fatalf("%d hours: %v", len(hs), hs)
	}
	for _, h := range hs {
		if h.GetHourMs() != hour.UnixMilli() {
			continue
		}
		u := h.GetUsage()
		if h.GetCwd() != "/p" || u.GetRequests() != 2 || u.GetUnpriced() != 1 || u.GetTokens().GetInput() != 2e6 {
			t.Fatalf("hour: %v", h)
		}
		// Only the priced request's cost.
		m, _ := prices.Embedded.Lookup("anthropic", priced)
		if want, _ := m.Cost(prices.Tokens{Input: 1e6}, hour); want.USD <= 0 || math.Abs(u.GetCost()-want.USD) > 1e-9 {
			t.Fatalf("cost %v, want %v", u.GetCost(), want)
		}
		return
	}
	t.Fatal("no row for the hour")
}

func TestLedgerKeepsASessionWhereItStarted(t *testing.T) {
	f := newLedgerFixture(t)
	f.write("s1",
		meterLine{ID: "a", At: now - 60, Model: priced, Cwd: "/p", In: 1},
		meterLine{ID: "b", At: now, Model: priced, Cwd: "/p/src", In: 1}, // its shell moved
	)
	f.write("s1.sub", meterLine{ID: "c", At: now, Model: priced, Cwd: "/p/.worktrees/w", In: 1})
	f.pass()
	f.write("s1", meterLine{ID: "d", At: now, Model: priced, Cwd: "/p/docs", In: 1})
	f.pass()
	if cwd := f.session("s1").GetCwd(); cwd != "/p" {
		t.Fatalf("session cwd %q", cwd)
	}
	for _, h := range f.hours() {
		if h.GetCwd() != "/p" {
			t.Fatalf("hour counted under %q", h.GetCwd())
		}
	}
}

// What a turn through an endpoint used is priced at the endpoint's
// provider, as Claude Code's through DeepSeek's Anthropic API at
// DeepSeek's prices, and left out through one whose prices are not known.
func TestLedgerPricesTurnsThroughEndpointsAtTheirProvider(t *testing.T) {
	f := newLedgerFixture(t)
	at := func(sec int64) int64 { return (now + sec) * 1000 }
	unpriced := &apppb.Turn_Unpriced{Unpriced: true}
	running := &apppb.Turn{Id: turnID(3), StartedMs: at(30), Priced: unpriced}
	put := func(turns ...*apppb.Turn) {
		t.Helper()
		err := f.app.srv.Update(context.Background(), func(tx state.Tx) error {
			if err := tx.Put(natives, pastID("m", "s1"), []byte("v1")); err != nil {
				return err
			}
			if err := saveSession(tx, &apppb.Session{Id: "v1", Agent: "m", Native: "s1", Turns: 3}); err != nil {
				return err
			}
			for _, r := range turns {
				if err := saveTurn(tx, "v1", r); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	done := &apppb.TurnOutcome{Status: apppb.TurnStatus_TURN_STATUS_COMPLETED}
	put(
		&apppb.Turn{Id: turnID(1), StartedMs: at(0), EndedMs: at(10), Outcome: done, Priced: unpriced},
		&apppb.Turn{Id: turnID(2), StartedMs: at(20), EndedMs: at(25), Outcome: done, Priced: &apppb.Turn_PricedAt{PricedAt: "deepseek"}},
		running,
	)
	const deepseek = "deepseek-v4-pro"
	f.write("s1",
		meterLine{ID: "relayed", At: now + 5, Model: priced, In: 1},
		meterLine{ID: "deepseek", At: now + 22, Model: deepseek, In: 1e6},
		meterLine{ID: "relaying", At: now + 35, Model: priced, In: 1},
	)
	f.pass()
	ms := f.session("s1").GetModels()
	m, _ := prices.Embedded.Lookup("deepseek", deepseek)
	want, _ := m.Cost(prices.Tokens{Input: 1e6}, time.Unix(now+22, 0))
	if len(ms) != 2 || ms[0].GetRequests() != 2 || ms[0].GetUnpriced() != 2 ||
		ms[1].GetUnpriced() != 0 || want.USD <= 0 || math.Abs(ms[1].GetCost()-want.USD) > 1e-9 {
		t.Fatalf("models: %s", showModels(f.session("s1")))
	}

	// Once the running turn ends, what comes after it is priced again.
	running.EndedMs, running.Outcome = at(40), done
	put(running)
	f.write("s1", meterLine{ID: "after", At: now + 50, Model: priced, In: 1})
	f.pass()
	if m := f.session("s1").GetModels()[0]; m.GetRequests() != 3 || m.GetUnpriced() != 2 {
		t.Fatalf("models: %s", showModels(f.session("s1")))
	}
}

func TestLedgerSumsAgainWithOtherPrices(t *testing.T) {
	f := newLedgerFixture(t)
	// A model the catalog does not price, which models.dev comes to.
	f.write("s1", meterLine{ID: "a", At: now, Model: "claude-x", Cwd: "/p", In: 1e6})
	f.pass()
	before := f.session("s1").GetModels()[0].GetCost()
	c, err := prices.FromModelsDev([]byte(`{"anthropic":{"models":{"claude-x":{"cost":{"input":1000,"output":1}}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	f.app.prices.Store(prices.New(c))
	f.pass()
	m := f.session("s1").GetModels()[0]
	if m.GetRequests() != 1 || math.Abs(m.GetCost()-1000) > 1e-9 || before == 1000 {
		t.Fatalf("cost %v after %v, %d requests", m.GetCost(), before, m.GetRequests())
	}
}

func TestLedgerHoursNameAWorktreesCheckout(t *testing.T) {
	f := newLedgerFixture(t)
	f.write("s1", meterLine{ID: "a", At: now, Model: priced, Cwd: osPath("/p/.claude/worktrees/w"), In: 1})
	f.write("s2", meterLine{ID: "b", At: now, Model: priced, Cwd: osPath("/q"), In: 1})
	f.pass()
	got := map[string]string{}
	for _, h := range f.hours() {
		got[h.GetCwd()] = h.GetCheckout()
	}
	if got[osPath("/p/.claude/worktrees/w")] != osPath("/p") || got[osPath("/q")] != "" {
		t.Fatalf("checkouts %v", got)
	}
}

func TestLedgerHoursKeepTheCheckoutOfARemovedWorktree(t *testing.T) {
	f := newLedgerFixture(t)
	main := t.TempDir()
	tree := filepath.Join(t.TempDir(), "review")
	if err := os.MkdirAll(filepath.Join(main, ".git", "worktrees", "review"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(tree, 0o700); err != nil {
		t.Fatal(err)
	}
	gitdir := "gitdir: " + filepath.Join(main, ".git", "worktrees", "review") + "\n"
	if err := os.WriteFile(filepath.Join(tree, ".git"), []byte(gitdir), 0o600); err != nil {
		t.Fatal(err)
	}
	f.write("s1", meterLine{ID: "a", At: now, Model: priced, Cwd: tree, In: 1})
	f.pass()
	if err := os.RemoveAll(tree); err != nil {
		t.Fatal(err)
	}
	// The Node starts again, reading every record anew.
	f.l = newLedger()
	f.write("s1", meterLine{ID: "b", At: now, Model: priced, Cwd: tree, In: 1})
	f.pass()
	for _, h := range f.hours() {
		if h.GetCwd() == tree && h.GetCheckout() != main {
			t.Fatalf("hour %v", h)
		}
	}
}

// Version one cannot distinguish measured windows or account for
// compaction boundaries in records it has already scanned.
func TestLedgerRebuildsBeforeUsingVersionOneContext(t *testing.T) {
	f := newLedgerFixture(t)
	f.write("s1", meterLine{At: now - 30, In: 100, Model: priced}, meterLine{At: now, Compacted: true})
	old, err := proto.Marshal(&apppb.SessionUsage{Context: 100, Window: 200000})
	if err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	if err := gob.NewEncoder(&b).Encode(ledgerSnapshot{Version: 1, Sessions: map[string][]byte{pastID("m", "s1"): old}}); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "ledger")
	if err := os.WriteFile(path, b.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	if ok, err := f.l.restore(path, f.app); ok || err != nil {
		t.Fatalf("accepted old usage: %v, %v", ok, err)
	}
	f.pass()
	if s := f.session("s1"); s.GetContext() != 0 || len(s.GetModels()) != 1 {
		t.Fatalf("rebuilt usage: %v", s)
	}
}

// Upgrading past snapshot version 3 invalidates unchanged snapshots so a
// newly metered agent re-reads historical transcript lines from offset 0.
func TestLedgerRebuildsVersionThreeSnapshotForNewMeter(t *testing.T) {
	f := newLedgerFixture(t)
	f.write("s1", meterLine{ID: "r1", At: now - 30, In: 100, Out: 20, Model: priced, Cwd: "/p"})
	f.pass()
	path := filepath.Join(t.TempDir(), "ledger")
	if err := f.l.save(path); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var snap ledgerSnapshot
	if err := gob.NewDecoder(bytes.NewReader(raw)).Decode(&snap); err != nil {
		t.Fatal(err)
	}
	// Simulate an unchanged version-3 snapshot written before the new meter
	// existed: same prices/book sums and file position already at EOF, but
	// with empty session usage.
	snap.Version = 3
	snap.Sessions = nil
	snap.Hours = nil
	var b bytes.Buffer
	if err := gob.NewEncoder(&b).Encode(&snap); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}

	f.store = memStore()
	f.app = New(Offered{ID: "m", Name: "M", Agent: f.agent})
	openState(f.app, f.store)
	f.l = newLedger()
	if ok, err := f.l.restore(path, f.app); ok || err != nil {
		t.Fatalf("accepted version-3 snapshot: ok=%v err=%v", ok, err)
	}
	f.pass()
	if got := showModels(f.session("s1")); !strings.HasPrefix(got, priced+":1:100/0/0/20:") {
		t.Fatalf("historical line was not re-metered: %s", got)
	}
}

// A ledger taken up from a snapshot, as on the Node starting again, reads
// only what the records gained since, and sums as one that read them all.
func TestLedgerTakesUpFromItsSnapshot(t *testing.T) {
	f := newLedgerFixture(t)
	// Without ids, a request read twice would count twice.
	f.write("s1", meterLine{At: now - 60, Model: priced, Cwd: "/p", In: 100, Out: 1})
	f.write("s1.sub", meterLine{At: now - 30, Model: priced, In: 7})
	f.write("s2", meterLine{ID: "r1", At: now - 20, Model: priced, Cwd: "/q", In: 5})
	f.pass()
	path := filepath.Join(t.TempDir(), "ledger")
	if err := f.l.save(path); err != nil {
		t.Fatal(err)
	}

	f.l = newLedger()
	if ok, err := f.l.restore(path, f.app); !ok || err != nil {
		t.Fatalf("restore: %v, %v", ok, err)
	}
	f.write("s1", meterLine{At: now, Model: priced, In: 10, Out: 2})
	f.write("s2", meterLine{ID: "r1", At: now - 20, Model: priced, Cwd: "/q", In: 5}) // seen before
	f.pass()
	if got := showModels(f.session("s1")); !strings.HasPrefix(got, priced+":3:117/0/0/3:") {
		t.Fatalf("s1: %s", got)
	}
	if got := showModels(f.session("s2")); !strings.HasPrefix(got, priced+":1:5/0/0/0:") {
		t.Fatalf("s2: %s", got)
	}
}

// A Node starting again from its snapshot publishes the sums it took up,
// not only those its records gained since: its rows were not kept.
func TestLedgerPublishesTheSumsOfItsSnapshot(t *testing.T) {
	f := newLedgerFixture(t)
	f.write("s1", meterLine{ID: "a", At: now - 60, Model: priced, Cwd: "/p", In: 100})
	f.pass()
	path := filepath.Join(t.TempDir(), "ledger")
	if err := f.l.save(path); err != nil {
		t.Fatal(err)
	}

	f.store = memStore()
	f.app = New(Offered{ID: "m", Name: "M", Agent: f.agent})
	openState(f.app, f.store)
	f.l = newLedger()
	if ok, err := f.l.restore(path, f.app); !ok || err != nil {
		t.Fatalf("restore: %v, %v", ok, err)
	}
	f.pass()
	if f.session("s1") == nil || len(f.hours()) == 0 {
		t.Fatalf("usage %v, hours %v", f.session("s1"), f.hours())
	}
}

// The same prices read again, as on every start, leave the sums alone.
func TestLedgerKeepsItsSumsForTheSamePrices(t *testing.T) {
	f := newLedgerFixture(t)
	f.write("s1", meterLine{At: now, Model: priced, In: 100})
	f.pass()
	head := func() uint64 {
		page, err := f.app.srv.Read(context.Background(), usage, 0, 1000, 1<<20)
		if err != nil {
			t.Fatal(err)
		}
		return page.Head
	}
	before := head()
	f.app.prices.Store(prices.New(nil))
	f.pass()
	if head() != before {
		t.Fatal("the sums were made again")
	}
}

func TestLedgerPublishesMoreRowsThanOneTransactionTakes(t *testing.T) {
	f := newLedgerFixture(t)
	const hours = 5000 // above the state's 4096 rows a transaction
	lines := make([]meterLine, hours)
	for i := range lines {
		lines[i] = meterLine{ID: fmt.Sprint("r", i), At: now - int64(i)*3600, Model: priced, Cwd: "/p", In: 1, Out: 1}
	}
	f.write("s1", lines...)
	f.pass()
	if len(f.l.dirty) != 0 {
		t.Fatalf("%d rows left unpublished", len(f.l.dirty))
	}
	if m := f.session("s1").GetModels()[0]; m.GetRequests() != hours {
		t.Fatalf("requests %d", m.GetRequests())
	}
}
