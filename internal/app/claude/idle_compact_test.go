package claude

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
)

func TestCompactBoundaryReportsOnlyKnownCounts(t *testing.T) {
	a := meter{}
	boundary := func(meta string) *apppb.CompactBoundary {
		t.Helper()
		items := a.Line([]byte(`{"type":"system","uuid":"b1","subtype":"compact_boundary","timestamp":"2026-01-01T00:00:00Z","compactMetadata":` + meta + `}`))
		if len(items) != 1 || items[0].Boundary == nil || items[0].At.IsZero() {
			t.Fatalf("boundary: %v", items)
		}
		return items[0].Boundary
	}
	got := boundary(`{"trigger":"auto","preTokens":123000,"postTokens":15000}`)
	if got.Trigger != "auto" || got.GetBeforeTokens() != 123000 || got.GetAfterTokens() != 15000 {
		t.Fatalf("auto: %v", got)
	}
	got = boundary(`{"trigger":"manual","preTokens":0}`)
	if got.Trigger != "manual" || got.BeforeTokens == nil || got.AfterTokens != nil {
		t.Fatalf("manual: %v", got)
	}
}

func TestCompactFallbackKeepsProviderLimit(t *testing.T) {
	p := secretProvider(t, apppb.ProviderKind_PROVIDER_KIND_ENDPOINT, "synthetic")
	p.ContextWindow = 200000
	fallback := compactFallback(app.SessionRef{Provider: p, IdleCompact: true})
	args, err := sessionSettings(p, "off", fallback)
	var settings struct {
		AutoMemoryEnabled  *bool
		AutoCompactEnabled *bool
		IdleCompaction     *bool
		Env                map[string]string
	}
	if err != nil || len(args) != 2 || json.Unmarshal([]byte(args[1]), &settings) != nil ||
		settings.AutoCompactEnabled == nil || *settings.AutoCompactEnabled || settings.IdleCompaction == nil || *settings.IdleCompaction ||
		settings.AutoMemoryEnabled == nil || *settings.AutoMemoryEnabled ||
		settings.Env["ANTHROPIC_BASE_URL"] != p.BaseURL || settings.Env["CLAUDE_CODE_AUTO_COMPACT_WINDOW"] != "200000" ||
		settings.Env["DISABLE_COMPACT"] != "0" || settings.Env["DISABLE_AUTO_COMPACT"] != "1" {
		t.Fatalf("settings: %v, %v", args, err)
	}
	inherited := []string{"CLAUDE_CODE_AUTO_COMPACT_WINDOW=150000", "DISABLE_AUTO_COMPACT=0"}
	env := compactEnv(slices.Clone(inherited), fallback)
	if slices.Contains(env, inherited[0]) || slices.Contains(env, inherited[1]) || !slices.Contains(env, "CLAUDE_CODE_AUTO_COMPACT_WINDOW=200000") {
		t.Fatalf("environment: %v", env)
	}
}

func TestCompactFallbackDoesNotDisplaceCarriedWork(t *testing.T) {
	retireAt(t, time.Hour, time.Hour)
	h := heldHarness(t)
	h.agent.PruneAround(known(true))
	if _, err := h.turn(ctx(t), "before"); err != nil {
		t.Fatal(err)
	}
	h.agent.Detach()
	h.agent = h.nextNode()
	h.agent.PruneAround(known(true))
	h.ref.IdleCompact = true
	if _, err := h.turn(ctx(t), "after"); err != nil || h.launches() != 1 {
		t.Fatalf("lost carried process: %v, launches %d", err, h.launches())
	}
}

func TestCompactFallbackSwitchesAtRest(t *testing.T) {
	retireAt(t, time.Hour, 0)
	h := newHarness(t)
	h.agent.PruneAround(known(false))
	turn := func(managed bool) {
		t.Helper()
		h.ref.IdleCompact = managed
		if _, err := h.turn(ctx(t), "next"); err != nil {
			t.Fatal(err)
		}
	}
	turn(false)
	h.agent.retireDone()
	turn(true)
	turn(true)
	h.agent.retireDone()
	turn(false)
	log := h.logLines()
	if len(log) != 3 || !strings.Contains(log[1], `"CLAUDE_CODE_AUTO_COMPACT_WINDOW":"1000000"`) ||
		!strings.Contains(log[1], "--resume="+native(h.ref)) || strings.Contains(log[2], "--settings") {
		t.Fatalf("launches: %v", log)
	}
}

func TestCompactLineChangesOnlyAtRest(t *testing.T) {
	for _, state := range []string{"rest", "background", "scheduled"} {
		t.Run(state, func(t *testing.T) {
			retireAt(t, time.Hour, 0)
			h := newHarness(t)
			h.agent.PruneAround(known(state == "background"))
			h.ref.IdleCompact = true
			h.ref.IdleCompactThreshold = 300000
			prompt := "before"
			if state == "scheduled" {
				prompt = "cron"
			}
			if _, err := h.turn(ctx(t), prompt); err != nil {
				t.Fatal(err)
			}
			h.agent.retireDone()
			if state == "scheduled" && h.wakes() == "" {
				t.Fatal("no pending wakeup")
			}
			h.ref.IdleCompactThreshold = 120000
			if state != "scheduled" {
				prompt = "after"
			}
			if _, err := h.turn(ctx(t), prompt); err != nil {
				t.Fatal(err)
			}
			want := 1
			if state == "rest" {
				want = 2
			}
			if h.launches() != want {
				t.Fatalf("got %d launches, want %d", h.launches(), want)
			}
		})
	}
}

func TestCompactLineManagedSettings(t *testing.T) {
	for _, tc := range []struct {
		threshold, capacity int64
		window              string
	}{
		{300000, 1000000, "1000000"},
		{140000, 200000, "200000"},
		{85000, 128000, "128000"},
		{57000, 100000, "100000"},
		{110000, 0, "1000000"},
		{10000, 0, "1000000"},
	} {
		for _, p := range []*app.Provider{nil, {Bridged: true, ContextWindow: tc.capacity}} {
			r := app.SessionRef{Provider: p, IdleCompact: true, IdleCompactThreshold: tc.threshold}
			fallback := compactFallback(r)
			want := tc.window
			if p == nil {
				want = "1000000"
			}
			if fallback[nativeWindow] != want || fallback["DISABLE_AUTO_COMPACT"] != "1" {
				t.Fatalf("threshold %d: %v", tc.threshold, fallback)
			}
			r.IdleCompact = false
			if compactFallback(r) != nil {
				t.Fatal("off retained an override")
			}
			if p != nil {
				env := providerSettings(p)["env"].(map[string]string)
				if _, set := env["CLAUDE_CODE_AUTO_COMPACT_WINDOW"]; set {
					t.Fatal("capacity overrode the user's native window")
				}
				if (env["CLAUDE_CODE_DISABLE_1M_CONTEXT"] == "1") != (tc.capacity > 0 && tc.capacity <= 200000) {
					t.Fatalf("incorrect capacity guard for %d", tc.capacity)
				}
			}
		}
	}
}
