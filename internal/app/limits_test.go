package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func testWindow(id string) *apppb.LimitWindow {
	return &apppb.LimitWindow{Id: id, Label: id, Kind: apppb.LimitKind_LIMIT_KIND_OTHER, UsedFraction: proto.Float64(.4), Status: apppb.LimitStatus_LIMIT_STATUS_OK}
}

func TestLimitsMergeBoundAndRejectMalformed(t *testing.T) {
	f := newFixture(t)
	create(f)
	o := &output{a: f.app, id: sid, t: &turn{ctx: f.ctx}}
	for i := 0; i < 12; i++ {
		limitsMust(t, o.Limits([]*apppb.LimitWindow{testWindow(fmt.Sprint(i))}))
	}
	row := &apppb.ProviderLimits{}
	limitsMust(t, proto.Unmarshal(f.rows(limits)["home:gate"], row))
	if len(row.Windows) != MaxLimitWindows || row.Windows[0].GetId() != "11" || row.Windows[7].GetId() != "4" {
		t.Fatalf("windows: %v", row)
	}
	if row.Windows[0].GetAgent() != "gate" || row.Windows[0].GetObservedAtMs() == 0 {
		t.Fatalf("missing provenance: %v", row)
	}
	windows := func() []*apppb.LimitWindow {
		row := &apppb.ProviderLimits{}
		limitsMust(t, proto.Unmarshal(f.rows(limits)["home:gate"], row))
		return row.GetWindows()
	}
	nan := testWindow("nan")
	nan.UsedFraction = proto.Float64(math.NaN())
	long := testWindow(strings.Repeat("x", 129))
	for _, tc := range []struct {
		windows []*apppb.LimitWindow
		dropped bool
	}{
		{nil, false}, // an event of status alone
		{[]*apppb.LimitWindow{UnreadLimitWindow("five_hour")}, true},
		{[]*apppb.LimitWindow{nil}, true},
		{[]*apppb.LimitWindow{nan}, true},
		{[]*apppb.LimitWindow{long}, true},
		{make([]*apppb.LimitWindow, 9), true},
	} {
		before := windows()
		limitsMust(t, f.srv.Update(f.ctx, func(tx state.Tx) error {
			return putMessage(tx, limits, "home:gate", &apppb.ProviderLimits{Provider: "home:gate", Windows: before, RefreshFailedAtMs: 1})
		}))
		limitsMust(t, o.Limits(tc.windows))
		after := &apppb.ProviderLimits{}
		limitsMust(t, proto.Unmarshal(f.rows(limits)["home:gate"], after))
		// The event is noted, a drop only when a window was left out, and
		// a failed collection stays until windows arrive.
		if !slices.EqualFunc(after.GetWindows(), before, func(a, b *apppb.LimitWindow) bool { return proto.Equal(a, b) }) ||
			after.GetEventAtMs() == 0 || (after.GetDroppedAtMs() != 0) != tc.dropped || after.GetRefreshFailedAtMs() != 1 {
			t.Fatalf("observation %v: %v", tc.windows, after)
		}
	}
	// Invalid windows are dropped alone; the valid ones in the same event are kept.
	limitsMust(t, o.Limits([]*apppb.LimitWindow{nan, testWindow("kept"), testWindow("kept"), long, UnreadLimitWindow("seven_day")}))
	w := windows()
	kept := slices.IndexFunc(w, func(w *apppb.LimitWindow) bool { return w.GetId() == "kept" })
	if kept != 0 || slices.ContainsFunc(w[1:], func(w *apppb.LimitWindow) bool {
		return w.GetId() == "kept" || w.GetId() == "nan" || w.GetId() == long.GetId() || w.GetId() == "seven_day"
	}) {
		t.Fatalf("mixed observation: %v", w)
	}
	sparse := testWindow("11")
	sparse.UsedFraction = nil
	sparse.Status = apppb.LimitStatus_LIMIT_STATUS_REACHED
	limitsMust(t, o.Limits([]*apppb.LimitWindow{sparse}))
	limitsMust(t, proto.Unmarshal(f.rows(limits)["home:gate"], row))
	if len(row.Windows) != 8 || row.Windows[0].UsedFraction != nil || row.Windows[0].GetStatus() != apppb.LimitStatus_LIMIT_STATUS_REACHED {
		t.Fatalf("sparse update: %v", row)
	}
	cancelled, cancel := context.WithCancel(f.ctx)
	cancel()
	o.t.ctx = cancelled
	if err := o.Limits([]*apppb.LimitWindow{testWindow("late")}); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled update: %v", err)
	}
}

func TestLimitsUseTurnProviderAndExcludeEndpoints(t *testing.T) {
	f := newProvidedFixture(t)
	create(f)
	f.must("provider.save", endpoint())
	o := &output{a: f.app, id: sid, t: &turn{ctx: f.ctx, ref: SessionRef{Provider: &Provider{ID: pid, Kind: apppb.ProviderKind_PROVIDER_KIND_ENDPOINT}}}}
	limitsMust(t, o.Limits([]*apppb.LimitWindow{testWindow("five_hour")}))
	if len(f.rows(limits)) != 0 {
		t.Fatal("endpoint acquired plan limits")
	}
	// The selected provider in the session can change while the turn finishes.
	p := endpoint()
	p.Kind = apppb.ProviderKind_PROVIDER_KIND_ACCOUNT
	p.Target, p.Dialects = nil, nil
	f.must("provider.save", p)
	o.t.ref.Provider.Kind = apppb.ProviderKind_PROVIDER_KIND_ACCOUNT
	limitsMust(t, o.Limits([]*apppb.LimitWindow{testWindow("five_hour")}))
	if len(f.rows(limits)) != 1 || f.rows(limits)[pid] == nil {
		t.Fatal("observation was not attributed to the turn's provider")
	}
	o.t.ref.Provider.SecretFile = f.app.keyFile(f.providerRow())
	p.Name = "Renamed"
	f.must("provider.save", p)
	if f.rows(limits)[pid] == nil {
		t.Fatal("rename lost plan")
	}
	p.Secret = "synthetic-replacement"
	f.must("provider.save", p)
	limitsMust(t, o.Limits([]*apppb.LimitWindow{testWindow("late")}))
	if f.rows(limits)[pid] != nil {
		t.Fatal("old plan survived a key change")
	}
	o.t.ref.Provider.SecretFile = f.app.keyFile(f.providerRow())
	limitsMust(t, o.Limits([]*apppb.LimitWindow{testWindow("new")}))
	if f.rows(limits)[pid] == nil {
		t.Fatal("replacement plan missing")
	}
	f.must("provider.delete", &apppb.DeleteProvider{Id: pid, Expected: f.providerRevision(pid)})
	limitsMust(t, o.Limits([]*apppb.LimitWindow{testWindow("late")}))
	if len(f.rows(limits)) != 0 {
		t.Fatal("deleted provider's row returned")
	}
}

func limitsMust(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// A window the agent stops reporting, as one recorded on the wrong plan,
// goes with the next event after it resets, not only as the Node starts.
func TestLimitsEventDropsResetWindows(t *testing.T) {
	f := newFixture(t)
	create(f)
	now := time.Now().UnixMilli()
	passed, coming := testWindow("five_hour"), testWindow("seven_day")
	passed.ResetsAtMs, coming.ResetsAtMs = now-1, now+86_400_000
	passed.Status = apppb.LimitStatus_LIMIT_STATUS_REACHED
	limitsMust(t, f.srv.Update(f.ctx, func(tx state.Tx) error {
		return putMessage(tx, limits, "home:gate", &apppb.ProviderLimits{Provider: "home:gate", Windows: []*apppb.LimitWindow{passed, coming}})
	}))
	o := &output{a: f.app, id: sid, t: &turn{ctx: f.ctx}}
	limitsMust(t, o.Limits([]*apppb.LimitWindow{testWindow("other")}))
	row := &apppb.ProviderLimits{}
	limitsMust(t, proto.Unmarshal(f.rows(limits)["home:gate"], row))
	var ids []string
	for _, w := range row.GetWindows() {
		ids = append(ids, w.GetId())
	}
	if !slices.Equal(ids, []string{"other", "seven_day"}) {
		t.Fatalf("kept %v", ids)
	}
}

// A plan's windows outlast a restart, but not their own reset: one that
// reset while the Node was down no longer says what is used.
func TestLimitsOutlastARestartButNotTheirReset(t *testing.T) {
	for _, v := range Volatile {
		if strings.HasPrefix(limits, v) {
			t.Fatalf("limits are kept as volatile under %s", v)
		}
	}
	f := newFixture(t)
	now := time.Now().UnixMilli()
	week, hours := testWindow("week"), testWindow("hours")
	week.ResetsAtMs, hours.ResetsAtMs = now+86_400_000, now-1
	reset := testWindow("reset")
	reset.ResetsAtMs = now - 1
	put := func(id string, windows ...*apppb.LimitWindow) {
		b, _ := proto.Marshal(&apppb.ProviderLimits{Provider: id, Windows: windows})
		limitsMust(t, f.srv.Update(f.ctx, func(tx state.Tx) error { return tx.Put(limits, id, b) }))
	}
	put("plan", week, hours)
	put("gone", reset)
	limitsMust(t, f.app.pruneLimits(f.ctx))
	rows := f.rows(limits)
	row := &apppb.ProviderLimits{}
	limitsMust(t, proto.Unmarshal(rows["plan"], row))
	if len(row.GetWindows()) != 1 || row.GetWindows()[0].GetId() != "week" {
		t.Fatalf("plan kept %v", row.GetWindows())
	}
	if _, ok := rows["gone"]; ok {
		t.Fatal("a row of reset windows only was kept")
	}
}

func TestHomePlanRejectsLateTurnAndBridge(t *testing.T) {
	// What became of each event is logged, by plan and reason, never by usage.
	var logged lockedBuffer
	defer slog.SetDefault(slog.Default())
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, nil)))
	f := newFixture(t)
	create(f)
	change := func(label string) {
		limitsMust(t, f.srv.Update(f.ctx, func(tx state.Tx) error { return saveAccount(tx, "gate", &apppb.AgentAccount{Label: label}, nil) }))
	}
	change("First")
	change("Second")
	f.must("session.send", send("observe"))
	f.started("observe")
	f.app.mu.Lock()
	active := f.app.active[sid]
	f.app.mu.Unlock()
	o := &output{a: f.app, id: sid, t: active}
	bridge := f.app.bridgeLimits("gate", nil)
	weekly := testWindow("weekly")
	weekly.UsedFraction = proto.Float64(0.73129)
	weekly.ResetsAtMs = 4102444800123
	windows := []*apppb.LimitWindow{weekly}
	planless := &output{a: f.app, id: sid, t: &turn{ctx: f.ctx, planless: true, homeVersion: active.homeVersion}}
	limitsMust(t, planless.Limits(windows))
	if f.rows(limits)["home:gate"] != nil {
		t.Fatal("planless turn updated the home plan")
	}
	limitsMust(t, o.Limits(windows))
	if f.rows(limits)["home:gate"] == nil {
		t.Fatal("current turn lost its plan")
	}
	change("Third")
	limitsMust(t, o.Account(&apppb.AgentAccount{Label: "Second"}, nil))
	if got := f.agentRow("gate").GetAccount().GetLabel(); got != "Third" {
		t.Fatalf("late report restored %q", got)
	}
	limitsMust(t, o.Limits(windows))
	limitsMust(t, bridge(f.ctx, windows))
	if f.rows(limits)["home:gate"] != nil {
		t.Fatal("previous account repopulated the plan")
	}
	logLimitsEvent("session", sid, "gate", 1, true, limitsOutcome{}, errors.New("SECRET-MARKER-123"))
	log := logged.String()
	if !strings.Contains(log, `msg="limits event" session=`+sid+` agent=gate plan=home:gate kept=1`) ||
		!strings.Contains(log, `level=INFO msg="limits event not kept" session=`+sid+` received=1 kept=0 reason=planless`) ||
		!strings.Contains(log, `level=WARN msg="limits event not kept" session=`+sid+` agent=gate kept=1 dropped=true reason=store`) ||
		strings.Count(log, `msg="limits event not kept"`) != 4 || strings.Count(log, `reason="sign-in replaced or signed out"`) != 2 {
		t.Fatalf("log:\n%s", log)
	}
	for _, forbidden := range []string{"used", "reset", "0.73129", "4102444800123", "secret-marker-123"} {
		if strings.Contains(strings.ToLower(log), forbidden) {
			t.Fatalf("limits log contains %q:\n%s", forbidden, log)
		}
	}
	f.agent.release <- nil
	f.waitIdle(sid)
}

func TestHomePlanRejectsLateRead(t *testing.T) {
	for _, failed := range []bool{false, true} {
		f := newFixture(t)
		read := &slowPlanGate{planGate: planGate{gate: f.agent, windows: []*apppb.LimitWindow{testWindow("old")}}, let: make(chan struct{})}
		if failed {
			read.err = errors.New("collection failed")
		}
		limitsMust(t, f.srv.Update(f.ctx, func(tx state.Tx) error { return saveAccount(tx, "gate", &apppb.AgentAccount{Label: "First"}, nil) }))
		done := make(chan struct{})
		f.app.gens.register(Offered{ID: "gate", Agent: read}, "")
		go func() { defer close(done); f.app.readPlan(f.ctx, "gate", "", false) }()
		f.eventually("read to start", func() bool { return read.waiting.Load() })
		limitsMust(t, f.srv.Update(f.ctx, func(tx state.Tx) error { return saveAccount(tx, "gate", &apppb.AgentAccount{Label: "Second"}, nil) }))
		limitsMust(t, f.app.bridgeLimits("gate", nil)(f.ctx, []*apppb.LimitWindow{testWindow("new")}))
		close(read.let)
		<-done
		var row apppb.ProviderLimits
		limitsMust(t, proto.Unmarshal(f.rows(limits)["home:gate"], &row))
		if len(row.Windows) != 1 || row.Windows[0].Id != "new" || row.RefreshFailedAtMs != 0 {
			t.Fatalf("late read failed=%v: %v", failed, &row)
		}
	}
}

// TestPlanReadKeepsWindowsChangedSince: a plan read that answers after
// an event of the same sign-in neither puts back what the event replaced
// nor crowds out what it added; what no event changed, it replaces.
func TestPlanReadKeepsWindowsChangedSince(t *testing.T) {
	used := func(id string, fraction float64) *apppb.LimitWindow {
		w := testWindow(id)
		w.UsedFraction = proto.Float64(fraction)
		return w
	}
	var full []*apppb.LimitWindow
	for i := range MaxLimitWindows {
		full = append(full, testWindow(fmt.Sprintf("w%d", i)))
	}
	cases := []struct {
		name       string
		kept, read []*apppb.LimitWindow
		event      *apppb.LimitWindow
		want       map[string]float64
	}{
		{"same window", nil, []*apppb.LimitWindow{testWindow("five"), testWindow("week")}, used("five", .9), map[string]float64{"five": .9, "week": .4}},
		{"full read", nil, full, used("five", .9), map[string]float64{"five": .9, "w0": .4, "w1": .4, "w2": .4, "w3": .4, "w4": .4, "w5": .4, "w6": .4}},
		{"unchanged window", []*apppb.LimitWindow{used("five", .1), used("week", .1)}, []*apppb.LimitWindow{testWindow("five"), testWindow("week")}, used("week", .9), map[string]float64{"five": .4, "week": .9}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx := t.Context()
				read := &slowPlanGate{planGate: planGate{gate: &gate{}, windows: c.read}, let: make(chan struct{})}
				a := New(Offered{ID: "gate", Agent: read})
				srv := openState(a, memStore())
				defer func() { _ = srv.Close() }()
				limitsMust(t, a.publishAgents(ctx))
				limitsMust(t, srv.Update(ctx, func(tx state.Tx) error { return saveAccount(tx, "gate", &apppb.AgentAccount{Label: "First"}, nil) }))
				if c.kept != nil {
					limitsMust(t, a.bridgeLimits("gate", nil)(ctx, c.kept))
				}
				done := make(chan struct{})
				go func() { defer close(done); a.readPlan(ctx, "gate", "", true) }()
				synctest.Wait()
				limitsMust(t, a.bridgeLimits("gate", nil)(ctx, []*apppb.LimitWindow{c.event}))
				close(read.let)
				<-done
				var row apppb.ProviderLimits
				b, _, err := srv.Get(ctx, limits, "home:gate")
				limitsMust(t, err)
				limitsMust(t, proto.Unmarshal(b.Data, &row))
				got := map[string]float64{}
				for _, w := range row.Windows {
					got[w.Id] = w.GetUsedFraction()
				}
				if fmt.Sprint(got) != fmt.Sprint(c.want) {
					t.Fatalf("plan after a late read: %v, want %v", got, c.want)
				}
			})
		})
	}
}

// lockedBuffer takes the Node's log while its goroutines go on writing.
type lockedBuffer struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}
