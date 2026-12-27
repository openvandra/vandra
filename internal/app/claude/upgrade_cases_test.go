package claude

import (
	"context"
	"errors"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
)

func TestCompactUpgradePendingSchedule(t *testing.T) {
	retireAt(t, time.Hour, 0)
	h := newHarness(t)
	h.agent.PruneAround(known(false))
	h.ref.IdleCompact, h.ref.IdleCompactThreshold = true, 300000
	c, cancel := context.WithCancel(ctx(t))
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := h.turn(c, "cron-interrupted")
		done <- err
	}()
	for !h.logged("scheduled")() {
		if c.Err() != nil {
			t.Fatal(c.Err())
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	h.agent.retireDone()
	p := h.running(sid)
	p.mu.Lock()
	w := p.wakeups
	p.mu.Unlock()
	if !w.called || w.known || w.count != 0 {
		t.Fatal("expected an unconfirmed schedule")
	}
	h.ref.IdleCompactThreshold = 120000
	if got, err := h.turn(ctx(t), "after"); err != nil || !replied(got, "after") || h.launches() != 1 {
		t.Fatalf("interrupted schedule lost: %v, launches %d", err, h.launches())
	}
}

func TestCompactUpgradeSameID(t *testing.T) {
	retireAt(t, time.Hour, 0)
	h := heldHarness(t)
	h.agent.PruneAround(known(true))
	p := secretProvider(t, apppb.ProviderKind_PROVIDER_KIND_ENDPOINT, "synthetic")
	p.BaseURL = "http://127.0.0.1:1"
	h.ref.Provider = p
	if _, err := h.turn(ctx(t), "before"); err != nil {
		t.Fatal(err)
	}
	h.ref.Native = native(h.ref)
	h.agent.Detach()
	h.agent = h.nextNode()
	h.agent.PruneAround(known(true))
	h.agent.adoptResting(ctx(t))
	p.BaseURL = "http://127.0.0.1:2"
	if held, _ := h.agent.Held(ctx(t), h.ref); !held {
		t.Error("released a message to the old endpoint")
	}
	if _, err := h.turn(ctx(t), "other"); !errors.Is(err, errCarriesWork) || h.launches() != 1 {
		t.Fatalf("sent to the wrong endpoint or ended its work: %v", err)
	}
	h.agent.PruneAround(known(false))
	h.agent.retireDone()
	if got, err := h.turn(ctx(t), "after"); err != nil || !replied(got, "after") || h.launches() != 2 {
		t.Fatalf("failed to switch after work finished: %v", err)
	}
}

func TestCompactUpgradeParent(t *testing.T) {
	retireAt(t, time.Hour, 0)
	h := heldHarness(t)
	h.agent.PruneAround(known(true))
	h.ref.Provider = &app.Provider{ID: "example", Bridged: true, BaseURL: "http://127.0.0.1:1", ContextWindow: 200000}
	if _, err := h.turn(ctx(t), "cron"); err != nil {
		t.Fatal(err)
	}
	h.ref.Native = native(h.ref)
	wake := h.wakes()
	// The earlier Node stripped the marker but retained the extension flag.
	const key = "CLAUDE_CODE_DISABLE_1M_CONTEXT"
	parent := []string{"CLAUDECODE=1", key + "=1"}
	t.Setenv(key, "1")
	saveOldTag(t, h)
	if slices.Contains(app.CleanAgentEnv(parent), key+"=1") {
		t.Fatal("expected the parent setting to be stripped")
	}
	if err := os.Unsetenv(key); err != nil {
		t.Fatal(err)
	}
	h.agent.Detach()
	h.agent = h.nextNode()
	h.agent.PruneAround(known(false))
	h.agent.adoptResting(ctx(t))
	select {
	case <-h.running(sid).caughtUp:
	case <-ctx(t).Done():
		t.Fatal("holder replay did not complete")
	}
	h.agent.retireDone()
	if held, err := h.agent.Held(ctx(t), h.ref); !held || err == nil {
		t.Errorf("unverifiable legacy login needs a bounded wait: %v, %v", held, err)
	}
	if _, err := h.turn(ctx(t), "other"); !errors.Is(err, errCarriesWork) || h.launches() != 1 || wake == "" || h.wakes() != wake {
		t.Fatalf("unverified turn or lost wake: %v, launches %d, wake %q", err, h.launches(), h.wakes())
	}
}

func saveOldTag(t *testing.T, h *harness) {
	t.Helper()
	digest := oldWindowDigest(t, *h.ref.Provider)
	p := h.running(sid)
	h.agent.mu.Lock()
	p.mu.Lock()
	p.environment, p.identity, p.window = digest, "", 0
	provider := h.ref.Provider
	p.provider = provider.ID + "\x00" + provider.BaseURL + "\x00" + provider.SecretFile + "\x00quiet\x00picked"
	if provider.ContextWindow > 0 {
		p.provider += "/" + strconv.FormatInt(provider.ContextWindow, 10)
	}
	p.mu.Unlock()
	h.agent.mu.Unlock()
	p.keep()
}

func TestCompactUpgradeCurrentTag(t *testing.T) {
	for _, kind := range []string{"scheduled", "background"} {
		t.Run(kind, func(t *testing.T) {
			retireAt(t, time.Hour, 0)
			h := heldHarness(t)
			h.agent.PruneAround(known(true))
			p := secretProvider(t, apppb.ProviderKind_PROVIDER_KIND_ENDPOINT, "synthetic")
			p.Bridged, p.ContextWindow = true, 200000
			h.ref.Provider = p
			t.Setenv(nativeWindow, "180000")
			prompt := "before"
			if kind == "scheduled" {
				prompt = "cron"
			}
			if _, err := h.turn(ctx(t), prompt); err != nil {
				t.Fatal(err)
			}
			wake := h.wakes()
			h.ref.Native = native(h.ref)
			h.agent.Detach()
			h.agent = h.nextNode()
			h.agent.PruneAround(known(kind == "background"))
			h.agent.adoptResting(ctx(t))
			t.Setenv(nativeWindow, "120000")
			t.Setenv("CLAUDE_CODE_DISABLE_1M_CONTEXT", "1")
			for _, n := range []int64{0, 200000} {
				p.ContextWindow = n
				if held, err := h.agent.Held(ctx(t), h.ref); held || err != nil {
					t.Fatalf("capacity %d held: %v", n, err)
				}
				if got, err := h.turn(ctx(t), "after"); err != nil || !replied(got, "after") || h.launches() != 1 || h.wakes() != wake {
					t.Fatalf("capacity %d lost work: %v", n, err)
				}
			}
			if kind == "scheduled" {
				if wake == "" {
					t.Fatal("missing schedule")
				}
				if _, err := h.turn(ctx(t), "cron-cancelled"); err != nil {
					t.Fatal(err)
				}
			}
			h.agent.PruneAround(known(false))
			h.agent.retireDone()
			if _, err := h.turn(ctx(t), "settled"); err != nil || h.launches() != 2 ||
				!strings.Contains(strings.Join(h.logLines(), "\n"), `"CLAUDE_CODE_AUTO_COMPACT_WINDOW":"120000"`) {
				t.Fatalf("did not adopt the lower user window at rest: %v", err)
			}
		})
	}
}

func TestCompactUpgradeLoginChanges(t *testing.T) {
	for _, change := range []string{"account", "token", "key", "config"} {
		t.Run(change, func(t *testing.T) {
			retireAt(t, time.Hour, 0)
			h := newHarness(t)
			h.agent.PruneAround(known(true))
			kind := apppb.ProviderKind_PROVIDER_KIND_ACCOUNT
			if change == "key" {
				kind = apppb.ProviderKind_PROVIDER_KIND_ENDPOINT
			}
			p := secretProvider(t, kind, "synthetic")
			h.ref.Provider = p
			if _, err := h.turn(ctx(t), "before"); err != nil {
				t.Fatal(err)
			}
			switch change {
			case "account":
				p.ID = "another"
			case "config":
				t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
			default:
				if err := os.WriteFile(p.SecretFile, []byte("synthetic-next"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if held, _ := h.agent.Held(ctx(t), h.ref); !held {
				t.Fatal("changed login released while busy")
			}
			if _, err := h.turn(ctx(t), "blocked"); !errors.Is(err, errCarriesWork) {
				t.Fatalf("previous login received new work: %v", err)
			}
			h.agent.PruneAround(known(false))
			h.agent.retireDone()
			if _, err := h.turn(ctx(t), "new"); err != nil || h.launches() != 2 {
				t.Fatalf("login change did not replace process: %v", err)
			}
		})
	}
}

func TestCompactUpgradeSettingsLogin(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", dir)
	writeSettings(t, dir, `{"env":{"ANTHROPIC_BASE_URL":"https://one.invalid"}}`)
	first := environmentFor(app.SessionRef{})
	old := &process{environment: environmentDigest(first.base, true)}
	if first.err != nil || first.matches(old, nil) {
		t.Fatal("an old environment cannot prove a settings-only endpoint")
	}
	old.identity = first.identity
	writeSettings(t, dir, `{"autoCompactWindow":110000,"env":{"ANTHROPIC_BASE_URL":"https://one.invalid"}}`)
	if !environmentFor(app.SessionRef{}).matches(old, nil) {
		t.Fatal("a compaction setting changed the login")
	}
	writeSettings(t, dir, `{"env":{"ANTHROPIC_BASE_URL":"https://two.invalid"}}`)
	if environmentFor(app.SessionRef{}).matches(old, nil) {
		t.Fatal("changed settings endpoint retained the old login")
	}
}

func TestCompactUpgradeUnmanagedSwitches(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	t.Setenv("DISABLE_AUTO_COMPACT", "1")
	t.Setenv("CLAUDE_AUTOCOMPACT_PCT_OVERRIDE", "50")
	t.Setenv(nativeWindow, "115000")
	s := app.SessionRef{Provider: &app.Provider{ID: "bridge", Bridged: true, ContextWindow: 128000}}
	first := environmentFor(s)
	if first.err != nil || len(first.fallback) != 1 || first.fallback[nativeWindow] != "115000" ||
		!slices.Contains(first.vars, "DISABLE_AUTO_COMPACT=1") || !slices.Contains(first.vars, "CLAUDE_AUTOCOMPACT_PCT_OVERRIDE=50") {
		t.Fatal("unmanaged launch replaced user preferences")
	}
	args, err := sessionSettings(s.Provider, "", first.fallback)
	if err != nil || len(args) != 2 || strings.Contains(args[1], "autoCompactEnabled") || strings.Contains(args[1], "idleCompaction") {
		t.Fatal("unmanaged launch changed enablement")
	}
	t.Setenv("CLAUDE_AUTOCOMPACT_PCT_OVERRIDE", "70")
	second := environmentFor(s)
	if second.err != nil || first.identity != second.identity || first.digest == second.digest {
		t.Fatal("the percentage must change only the next safe launch")
	}
}
