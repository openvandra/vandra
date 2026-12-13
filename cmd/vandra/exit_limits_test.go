package main

import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/Bowl42/vandra/internal/app"
	"github.com/Bowl42/vandra/internal/apppb"
	"github.com/Bowl42/vandra/internal/exit"
)

func TestExitPlanSurvivesRestartAndAccountChange(t *testing.T) {
	path := filepath.Join(t.TempDir(), "exit.db")
	db, err := exit.OpenDatabase(path)
	if err != nil {
		t.Fatal(err)
	}
	before := &exitEngines{database: db}
	if err = before.windows.Keep(db); err != nil {
		t.Fatal(err)
	}
	account := &apppb.AgentAccount{Label: "Synthetic Pro", Email: "a@example.invalid"}
	before.windows.SignedIn("codex", account)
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
	after.windows.SignedIn("codex", account)
	rows := after.Plans(t.Context(), []string{"home:codex"})
	if len(rows) != 1 || len(rows[0].Windows) != 1 || rows[0].Windows[0].Id != "weekly" {
		t.Fatalf("restarted limits = %v", rows)
	}
	after.windows.SignedIn("codex", &apppb.AgentAccount{Label: "Synthetic Other", Email: "b@example.invalid"})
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
	policy := exit.LendingPolicy{Agent: "claude", Own: true, Bridges: true, Plans: []*apppb.ProviderLimits{{Provider: id, Windows: []*apppb.LimitWindow{window("codex_spark:primary", 10), window("seven_day", 30)}}}}
	if err := e.setPolicy([]exit.LendingPolicy{policy}); err != nil {
		t.Fatal(err)
	}
	rows := e.Plans(t.Context(), []string{id})
	if len(rows) != 1 || len(rows[0].Windows) != 2 || rows[0].Windows[0].ObservedAtMs != 30 || rows[0].Windows[1].ObservedAtMs != 20 {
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
