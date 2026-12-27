package main

import (
	"bytes"
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
	"github.com/openvandra/vandra/internal/exit"
	"google.golang.org/protobuf/proto"
)

type setupTokenGuest struct {
	exit.Grants
	*exitEngines
}

func (setupTokenGuest) Peer(keywire.Peer) error                    { return nil }
func (setupTokenGuest) Open(keywire.Peer, *apppb.EngineOpen) error { return nil }
func (g setupTokenGuest) AnswersBridges(ctx context.Context, agent string) (bool, bool) {
	return g.Available(ctx, agent)
}

func TestExitSetupTokenLimits(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("standalone Exit hosting is not supported on Windows")
	}
	dir, bin := t.TempDir(), t.TempDir()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	t.Setenv("PATH", bin)
	// Strip inherited agent-session markers so ClearAgentEnv keeps the
	// synthetic standalone token even when the test runs under an agent.
	for _, entry := range os.Environ() {
		key, value, _ := strings.Cut(entry, "=")
		if app.AgentParent([]string{entry}) {
			_ = os.Unsetenv(key)
			t.Cleanup(func() { _ = os.Setenv(key, value) })
		}
	}
	// Answer only the discovery handshake, with no email or subscription.
	const cli = `#!/bin/sh
[ "$1" = --version ] && exit 0
[ -n "$CLAUDE_CODE_OAUTH_TOKEN" ] || exit 1
IFS= read -r line || exit 1
id=${line#*\"request_id\":\"}
id=${id%%\"*}
printf '{"type":"control_response","response":{"subtype":"success","request_id":"%s","response":{"account":{"tokenSource":"oauth"},"models":[{"value":"default","displayName":"Default"}]}}}\n' "$id"
IFS= read -r line
`
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte(cli), 0700); err != nil {
		t.Fatal(err)
	}
	start := func(token string) *exitEngines {
		t.Helper()
		t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", token)
		e, err := openExitEngines(t.Context(), dir, "", false, app.ClearAgentEnv(), "", "", false)
		if err != nil {
			t.Fatal(err)
		}
		if allowed, own := e.Available(t.Context(), "claude"); !allowed || !own {
			e.close()
			t.Fatal("setup-token sign-in not detected")
		}
		return e
	}

	const first = "synthetic-setup-token-a"
	e := start(first)
	defer func() { e.close() }()
	report := e.BridgeLimits("claude", nil)
	for _, w := range []*apppb.LimitWindow{
		{Id: "five_hour", Label: "5h", Kind: apppb.LimitKind_LIMIT_KIND_FIVE_HOUR},
		{Id: "seven_day", Label: "Weekly", Kind: apppb.LimitKind_LIMIT_KIND_WEEK},
	} {
		if err := report(t.Context(), []*apppb.LimitWindow{w}); err != nil {
			t.Fatal(err)
		}
	}
	e.refresh(t.Context())
	server := e.server()
	server.Grants = setupTokenGuest{exitEngines: e}
	b, err := (exit.Lister{Server: server}).Query(t.Context(), keywire.Peer{Role: keywire.RoleGuest}, nil)
	if err != nil {
		t.Fatal(err)
	}
	var out apppb.Engines
	if err = proto.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	if !out.ReportsLimits || len(out.Limits) != 1 || out.Limits[0].Provider != "home:claude" || len(out.Limits[0].Windows) != 2 {
		t.Fatalf("expected both home:claude windows, got %d plans", len(out.Limits))
	}
	status, err := e.status(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, private := range []string{first, e.claudeTokenHash} {
		if bytes.Contains(b, []byte(private)) || bytes.Contains([]byte(status), []byte(private)) {
			t.Fatal("guest listing or status disclosed a credential or its digest")
		}
	}

	e.close()
	e = start(first)
	if rows := e.Plans(t.Context(), []string{"home:claude"}); len(rows) != 1 || len(rows[0].Windows) != 2 {
		t.Fatal("lost limits after restart with the same token")
	}
	e.refreshAccount("claude", nil, nil, app.ErrSignedOut)
	if len(e.Plans(t.Context(), []string{"home:claude"})) != 0 {
		t.Fatal("listed token limits while signed out")
	}
	e.close()
	e = start("synthetic-setup-token-b")
	if rows := e.Plans(t.Context(), []string{"home:claude"}); len(rows) != 0 {
		t.Fatal("token rotation retained another login's limits")
	}
}

func TestExitSetupTokenLoginChange(t *testing.T) {
	path := filepath.Join(t.TempDir(), "exit.db")
	db, err := exit.OpenDatabase(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	e := &exitEngines{database: db, states: map[string]exitAgentStatus{}, claudeTokenHash: "synthetic-digest"}
	if err = e.windows.Keep(db); err != nil {
		t.Fatal(err)
	}
	e.refreshAccount("claude", &apppb.AgentAccount{}, nil, nil)
	late := e.BridgeLimits("claude", nil)
	windows := []*apppb.LimitWindow{{Id: "five_hour", Label: "5h", Kind: apppb.LimitKind_LIMIT_KIND_FIVE_HOUR}}
	if err = late(t.Context(), windows); err != nil {
		t.Fatal(err)
	}
	reader, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reader.Close() }()
	if _, err = reader.Exec("CREATE TRIGGER fail_change BEFORE DELETE ON plan_limits BEGIN SELECT RAISE(ABORT, 'synthetic'); END"); err != nil {
		t.Fatal(err)
	}
	email := &apppb.AgentAccount{Email: "a@example.invalid"}
	e.refreshAccount("claude", email, nil, nil)
	if len(e.Plans(t.Context(), []string{"home:claude"})) != 0 {
		t.Fatal("exposed old limits after invalidation failed")
	}
	if _, err = reader.Exec("DROP TRIGGER fail_change"); err != nil {
		t.Fatal(err)
	}
	e.refreshAccount("claude", email, nil, nil)
	if err = late(t.Context(), windows); err != nil {
		t.Fatal(err)
	}
	if err = e.BridgeLimits("claude", nil)(t.Context(), []*apppb.LimitWindow{{Id: "seven_day", Label: "Weekly", Kind: apppb.LimitKind_LIMIT_KIND_WEEK}}); err != nil {
		t.Fatal(err)
	}
	if rows := e.Plans(t.Context(), []string{"home:claude"}); len(rows) != 1 || len(rows[0].Windows) != 1 || rows[0].Windows[0].Id != "seven_day" {
		t.Fatal("failed to recover with only the email login's window")
	}
	e.refreshAccount("claude", &apppb.AgentAccount{}, nil, nil)
	if len(e.Plans(t.Context(), []string{"home:claude"})) != 0 {
		t.Fatal("setup token inherited email login's window")
	}
}

// A successful probe without a stable identity may still lend turns.
// Neither a plan name nor an unbound database row identifies that login.
func TestExitUnidentifiedClaudeLimits(t *testing.T) {
	db, err := exit.OpenDatabase(filepath.Join(t.TempDir(), "exit.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	e := &exitEngines{database: db, states: map[string]exitAgentStatus{}}
	if err = e.windows.Keep(db); err != nil {
		t.Fatal(err)
	}
	const home = "home:claude"
	windows := []*apppb.LimitWindow{{Id: "five_hour", Agent: "claude", Label: "5h", Kind: apppb.LimitKind_LIMIT_KIND_FIVE_HOUR}}
	if err = db.SavePlan(&apppb.ProviderLimits{Provider: home, Windows: windows}); err != nil {
		t.Fatal(err)
	}
	for _, label := range []string{"", "Claude Pro"} {
		e.refreshAccount("claude", &apppb.AgentAccount{Label: label}, nil, nil)
		if err = e.BridgeLimits("claude", nil)(t.Context(), windows); err != nil {
			t.Fatal(err)
		}
		if len(e.Plans(t.Context(), []string{home})) != 0 {
			t.Error("listed limits without a stable login")
		}
	}
	e.refreshAccount("claude", &apppb.AgentAccount{Email: "a@example.invalid"}, nil, nil)
	if len(e.Plans(t.Context(), []string{home})) != 0 {
		t.Fatal("email login inherited unbound limits")
	}
}
