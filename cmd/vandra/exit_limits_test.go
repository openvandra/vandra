package main

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
	"github.com/openvandra/vandra/internal/bridge"
	"github.com/openvandra/vandra/internal/exit"
)

func TestExitPlanSurvivesRestartAndAccountChange(t *testing.T) {
	path := filepath.Join(t.TempDir(), "exit.db")
	db, err := exit.OpenDatabase(path)
	if err != nil {
		t.Fatal(err)
	}
	before := &exitEngines{database: db, states: map[string]exitAgentStatus{}}
	if err = before.windows.Keep(db); err != nil {
		t.Fatal(err)
	}
	account := &apppb.AgentAccount{Label: "Synthetic Pro", Email: "a@example.invalid"}
	before.refreshAccount("codex", account, nil, nil)
	observe := before.BridgeLimits("codex", nil)
	if err = observe(t.Context(), []*apppb.LimitWindow{
		{Id: "weekly", Label: "Weekly", Kind: apppb.LimitKind_LIMIT_KIND_OTHER, ResetsAtMs: time.Now().Add(time.Hour).UnixMilli()},
		{Id: "expired", Label: "Expired", Kind: apppb.LimitKind_LIMIT_KIND_OTHER, ResetsAtMs: time.Now().Add(-time.Hour).UnixMilli()},
	}); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = exit.OpenDatabase(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	after := &exitEngines{database: db}
	if err = after.windows.Keep(db); err != nil {
		t.Fatal(err)
	}
	after.windows.SignedIn("codex", exit.AccountDigest(account))
	rows := after.Plans(t.Context(), []string{"home:codex"})
	if len(rows) != 1 || len(rows[0].Windows) != 1 || rows[0].Windows[0].Id != "weekly" {
		t.Fatalf("restarted limits = %v", rows)
	}
	after.windows.SignedIn("codex", exit.AccountDigest(&apppb.AgentAccount{Label: "Synthetic Other", Email: "b@example.invalid"}))
	if rows = after.Plans(t.Context(), []string{"home:codex"}); len(rows) != 0 {
		t.Fatalf("old account limits retained: %v", rows)
	}
}

func TestExitSignedOutReadingKeepsLearnedMetadata(t *testing.T) {
	path := filepath.Join(t.TempDir(), "exit.db")
	db, err := exit.OpenDatabase(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	e := &exitEngines{database: db, states: map[string]exitAgentStatus{}}
	if err = e.windows.Keep(db); err != nil {
		t.Fatal(err)
	}
	account := &apppb.AgentAccount{Label: "Synthetic Pro", Email: "a@example.invalid"}
	e.refreshAccount("codex", account, nil, nil)
	e.windows.Learn("codex", "", "synthetic-model", 200_000)
	if err = e.BridgeLimits("codex", nil)(t.Context(), []*apppb.LimitWindow{
		{Id: "weekly", Label: "Weekly", Kind: apppb.LimitKind_LIMIT_KIND_OTHER},
	}); err != nil {
		t.Fatal(err)
	}
	reader, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reader.Close() }()
	for _, probe := range []struct {
		account *apppb.AgentAccount
		err     error
	}{{nil, app.ErrSignedOut}, {account, nil}} {
		e.refreshAccount("codex", probe.account, nil, probe.err)
		rows := e.Plans(t.Context(), []string{"home:codex"})
		if len(rows) != 1 || len(rows[0].Windows) != 1 || rows[0].Windows[0].Id != "weekly" {
			t.Fatalf("limits after account probe: %v", rows)
		}
		var n int64
		if err = reader.QueryRow(`SELECT tokens FROM model_windows WHERE agent='codex' AND provider='' AND model='synthetic-model'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 200_000 {
			t.Fatalf("model window after account probe = %d", n)
		}
	}
}

func TestHostedExitUsesLatestObservationPerWindow(t *testing.T) {
	db, err := exit.OpenDatabase(filepath.Join(t.TempDir(), "exit.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	e := &exitEngines{database: db}
	const id = "home:claude"
	window := func(key string, at int64) *apppb.LimitWindow {
		return &apppb.LimitWindow{Id: key, Label: "Synthetic", Kind: apppb.LimitKind_LIMIT_KIND_OTHER, Agent: "claude", ObservedAtMs: at}
	}
	if err := db.SavePlan(&apppb.ProviderLimits{Provider: id, Windows: []*apppb.LimitWindow{window("codex_spark:primary", 20), window("seven_day", 10)}}); err != nil {
		t.Fatal(err)
	}
	policy := exit.LendingPolicy{Agent: "claude", Own: true, Bridges: true, Plans: []*apppb.ProviderLimits{{Provider: id, RefreshFailedAtMs: 31, Windows: []*apppb.LimitWindow{window("codex_spark:primary", 10), window("seven_day", 30)}}}}
	if err := e.setPolicy([]exit.LendingPolicy{policy}); err != nil {
		t.Fatal(err)
	}
	rows := e.Plans(t.Context(), []string{id})
	if len(rows) != 1 || rows[0].RefreshFailedAtMs != 31 || len(rows[0].Windows) != 2 || rows[0].Windows[0].ObservedAtMs != 30 || rows[0].Windows[1].ObservedAtMs != 20 {
		t.Fatalf("merged: %v", rows)
	}
	if rows = e.Plans(t.Context(), []string{"home:codex"}); len(rows) != 0 {
		t.Fatalf("other agent: %v", rows)
	}
	policy.Own = false
	if err := e.setPolicy([]exit.LendingPolicy{policy}); err == nil {
		t.Fatal("accepted a disabled sign-in")
	}
	if err := e.setPolicy(nil); err != nil {
		t.Fatal(err)
	}
	if rows = e.Plans(t.Context(), []string{id}); rows[0].Windows[1].ObservedAtMs != 10 {
		t.Fatalf("retained host observation: %v", rows)
	}
}

func TestExitAccountPlanTracksKeyAndRemoval(t *testing.T) {
	dir := privateExitDir(t)
	db, err := exit.OpenDatabase(filepath.Join(dir, "exit.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	e := &exitEngines{database: db}
	p := bridge.Provider{ID: "aaaaaaaaaaaaaaaaaaaaaaaaaa", Kind: apppb.ProviderKind_PROVIDER_KIND_ACCOUNT, SecretFile: filepath.Join(dir, "key")}
	entries := []exitProvider{{Agent: "claude", Provider: p}}
	replace := func(key string) {
		t.Helper()
		if err := os.WriteFile(p.SecretFile, []byte(key), 0600); err != nil {
			t.Fatal(err)
		}
		if err := e.replaceProviders(entries); err != nil {
			t.Fatal(err)
		}
	}
	check := func(want int) {
		t.Helper()
		rows, err := db.Plans([]string{p.ID})
		if err != nil || len(rows) != want {
			t.Fatalf("plans %v, want %d: %v", rows, want, err)
		}
	}
	replace("synthetic-a")
	report := e.BridgeLimits("claude", &p)
	windows := []*apppb.LimitWindow{{Id: "five_hour", Kind: apppb.LimitKind_LIMIT_KIND_FIVE_HOUR, Label: "5h"}}
	if err := report(t.Context(), windows); err != nil {
		t.Fatal(err)
	}
	e = &exitEngines{database: db}
	replace("synthetic-a")
	check(1)
	late := e.BridgeLimits("claude", &p)
	replace("synthetic-b")
	if err := late(t.Context(), windows); err != nil {
		t.Fatal(err)
	}
	check(0)
	if err := e.BridgeLimits("claude", &p)(t.Context(), windows); err != nil {
		t.Fatal(err)
	}
	check(1)
	if err := e.replaceProviders(nil); err != nil {
		t.Fatal(err)
	}
	check(0)
}

func TestHostedExitDropsBridgePlanOnHostAccountChange(t *testing.T) {
	db, err := exit.OpenDatabase(filepath.Join(t.TempDir(), "exit.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	e := &exitEngines{database: db, nodeHosted: true, states: map[string]exitAgentStatus{}}
	account := &apppb.AgentAccount{Email: "synthetic@example.invalid"}
	e.refreshAccount("codex", account, nil, nil)
	apply := func(version string) {
		t.Helper()
		if err := e.setPolicy([]exit.LendingPolicy{{Agent: "codex", Bridges: true, Own: true, HomeAccount: exit.AccountDigest(account), HomeVersion: version}}); err != nil {
			t.Fatal(err)
		}
	}
	apply("first")
	windows := []*apppb.LimitWindow{{Id: "codex:primary", Label: "5h", Kind: apppb.LimitKind_LIMIT_KIND_FIVE_HOUR}}
	report := e.BridgeLimits("codex", nil)
	if err := report(t.Context(), windows); err != nil {
		t.Fatal(err)
	}
	apply("first")
	if len(e.Plans(t.Context(), []string{"home:codex"})) != 1 {
		t.Fatal("unchanged policy lost plan")
	}
	apply("second")
	if err := report(t.Context(), windows); err != nil {
		t.Fatal(err)
	}
	if rows, err := db.Plans([]string{"home:codex"}); err != nil || len(rows) != 0 {
		t.Fatalf("stale bridge plan: %v %v", rows, err)
	}
	if err := e.BridgeLimits("codex", nil)(t.Context(), windows); err != nil {
		t.Fatal(err)
	}
	e = &exitEngines{database: db, nodeHosted: true}
	apply("third")
	if len(e.Plans(t.Context(), []string{"home:codex"})) != 0 {
		t.Fatal("restart revived stale plan")
	}
}

func TestHostedExitFutureObservationCannotWin(t *testing.T) {
	db, err := exit.OpenDatabase(filepath.Join(t.TempDir(), "exit.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	const id = "home:codex"
	now := time.Now()
	plan := func(at time.Time) *apppb.ProviderLimits {
		return &apppb.ProviderLimits{Provider: id, Windows: []*apppb.LimitWindow{{Id: "weekly", Agent: "codex", Kind: apppb.LimitKind_LIMIT_KIND_WEEK, Label: "Weekly", ObservedAtMs: at.UnixMilli()}}}
	}
	for _, futureHost := range []bool{false, true} {
		host, bridge := plan(now), plan(now.Add(23*time.Hour))
		if futureHost {
			host, bridge = bridge, host
		}
		if err := db.SavePlan(bridge); err != nil {
			t.Fatal(err)
		}
		e := &exitEngines{database: db}
		if err := e.setPolicy([]exit.LendingPolicy{{Agent: "codex", Own: true, Bridges: true, Plans: []*apppb.ProviderLimits{host}}}); err != nil {
			t.Fatal(err)
		}
		rows := e.Plans(t.Context(), []string{id})
		if len(rows) != 1 || len(rows[0].Windows) != 1 || rows[0].Windows[0].ObservedAtMs != now.UnixMilli() {
			t.Fatalf("future host=%v: %v", futureHost, rows)
		}
	}
}

func TestExitLateAccountLimits(t *testing.T) {
	db, err := exit.OpenDatabase(filepath.Join(t.TempDir(), "exit.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	e := &exitEngines{database: db, states: map[string]exitAgentStatus{}}
	if err = e.windows.Keep(db); err != nil {
		t.Fatal(err)
	}
	e.refreshAccount("codex", &apppb.AgentAccount{Email: "first@example.invalid"}, nil, nil)
	late := e.BridgeLimits("codex", nil)
	e.refreshAccount("codex", &apppb.AgentAccount{Email: "second@example.invalid"}, nil, nil)
	for _, item := range []struct {
		id     string
		report func(context.Context, []*apppb.LimitWindow) error
	}{{"new", e.BridgeLimits("codex", nil)}, {"old", late}} {
		if err = item.report(t.Context(), []*apppb.LimitWindow{{Id: item.id, Label: "Weekly", Kind: apppb.LimitKind_LIMIT_KIND_WEEK}}); err != nil {
			t.Fatal(err)
		}
	}
	rows := e.Plans(t.Context(), []string{"home:codex"})
	if len(rows) != 1 || len(rows[0].Windows) != 1 || rows[0].Windows[0].Id != "new" {
		t.Fatal("merged limits across account change")
	}
}

func TestHostedExitRejectsDifferentAccountWithSamePlan(t *testing.T) {
	db, err := exit.OpenDatabase(filepath.Join(t.TempDir(), "exit.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	e := &exitEngines{database: db, nodeHosted: true, states: map[string]exitAgentStatus{}}
	host := &apppb.AgentAccount{Label: "Pro", Email: "host@example.invalid"}
	e.refreshAccount("codex", &apppb.AgentAccount{Label: "Pro", Email: "other@example.invalid"}, nil, nil)
	w := &apppb.LimitWindow{Id: "weekly", Agent: "codex", Label: "Weekly", Kind: apppb.LimitKind_LIMIT_KIND_WEEK}
	id := "home:codex"
	policy := exit.LendingPolicy{Agent: "codex", Own: true, Bridges: true, HomeAccount: exit.AccountDigest(host), Plans: []*apppb.ProviderLimits{{Provider: id, Windows: []*apppb.LimitWindow{w}}}}
	if err = e.setPolicy([]exit.LendingPolicy{policy}); err != nil {
		t.Fatal(err)
	}
	if err = e.BridgeLimits("codex", nil)(t.Context(), []*apppb.LimitWindow{w}); err != nil {
		t.Fatal(err)
	}
	if rows, err := db.Plans([]string{id}); err != nil || len(rows) != 0 {
		t.Fatal("recorded another account's limits")
	}
	if len(e.Plans(t.Context(), []string{id})) != 0 {
		t.Fatal("reported mismatched host limits")
	}
	e.refreshAccount("codex", host, nil, nil)
	if len(e.Plans(t.Context(), []string{id})) != 1 {
		t.Fatal("missing verified host limits")
	}
}
