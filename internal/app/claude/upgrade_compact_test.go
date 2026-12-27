package claude

import (
	"crypto/sha256"
	"encoding/hex"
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

// Model the tag saved before capacity and compaction were separated.
// Do not use the current digest or current capacity overrides here.
func oldWindowDigest(t *testing.T, p app.Provider) string {
	t.Helper()
	known := p.ContextWindow > 0
	n := strconv.FormatInt(p.ContextWindow, 10)
	// Fixed bridge overrides from the previous release, independent
	// of the launch and provider helpers under test.
	bridge := map[string]string{
		"DISABLE_TELEMETRY": "1", "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC": "1", "CLAUDE_CODE_ENABLE_TELEMETRY": "0",
		"ANTHROPIC_DEFAULT_OPUS_MODEL": "opus", "ANTHROPIC_DEFAULT_SONNET_MODEL": "sonnet",
		"ANTHROPIC_DEFAULT_HAIKU_MODEL": "haiku", "ANTHROPIC_DEFAULT_FABLE_MODEL": "fable",
		"ANTHROPIC_MODEL": "", "ANTHROPIC_SMALL_FAST_MODEL": "", "CLAUDE_CODE_SUBAGENT_MODEL": "",
		"ANTHROPIC_API_KEY": "", "ANTHROPIC_AUTH_TOKEN": "", "ANTHROPIC_BASE_URL": "", "CLAUDE_CODE_OAUTH_TOKEN": "",
		"CLAUDE_CODE_USE_BEDROCK": "", "CLAUDE_CODE_USE_VERTEX": "", "CLAUDE_CODE_USE_FOUNDRY": "",
	}
	entries := []string{"CLAUDE_CODE_AUTO_COMPACT_WINDOW=" + n, "CLAUDE_CODE_MAX_CONTEXT_TOKENS=" + n}
	if !known {
		entries = nil
	}
	for key, value := range bridge {
		if value != "" {
			entries = append(entries, key+"="+value)
		}
	}
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		key = strings.ToUpper(key)
		if _, overridden := bridge[key]; overridden {
			continue
		}
		if known && (key == "CLAUDE_CODE_AUTO_COMPACT_WINDOW" || key == "CLAUDE_CODE_MAX_CONTEXT_TOKENS") {
			continue
		}
		if settingsKeys[key] || strings.HasPrefix(key, "ANTHROPIC_") || strings.HasPrefix(key, "CLAUDE_CODE_") ||
			key == "CLAUDE_CONFIG_DIR" || key == "HOME" || key == "USERPROFILE" || key == "DISABLE_TELEMETRY" || key == "DISABLE_AUTOUPDATER" {
			entries = append(entries, entry)
		}
	}
	slices.Sort(entries)
	sum := sha256.Sum256([]byte(strings.Join(entries, "\x00")))
	return hex.EncodeToString(sum[:])
}

func TestCompactUpgradeKeepsWork(t *testing.T) {
	for _, pair := range [][2]int64{{200000, 200000}, {1000000, 1000000}, {200000, 0}, {0, 200000}, {0, 128000}, {0, 1000000}} {
		window := pair[0]
		for _, kind := range []string{"background", "scheduled"} {
			t.Run(kind+"/"+strconv.FormatInt(window, 10)+"-to-"+strconv.FormatInt(pair[1], 10), func(t *testing.T) {
				retireAt(t, time.Hour, 0)
				t.Setenv("CLAUDE_CODE_AUTO_COMPACT_WINDOW", "260000")
				h := heldHarness(t)
				h.agent.PruneAround(known(true))
				p := secretProvider(t, apppb.ProviderKind_PROVIDER_KIND_ENDPOINT, "synthetic")
				p.Bridged, p.ContextWindow = true, window
				p.BaseURL = "http://127.0.0.1:1"
				h.ref.Provider = p
				if window == 0 {
					h.ref.IdleCompact = true
				}
				prompt := "before"
				if kind == "scheduled" {
					prompt = "cron"
				}
				if _, err := h.turn(ctx(t), prompt); err != nil {
					t.Fatal(err)
				}
				h.ref.Native = native(h.ref)
				wake := h.wakes()
				if kind == "scheduled" && wake == "" {
					t.Fatal("no wakeup before upgrade")
				}
				saveOldTag(t, h)
				h.ref.Provider.ContextWindow = pair[1]
				h.agent.Detach()
				h.agent = h.nextNode()
				h.agent.PruneAround(known(kind == "background"))
				h.agent.adoptResting(ctx(t))
				if !aliveProc(h.agent, sid) {
					t.Fatal("lost holder during adoption")
				}
				if kind == "scheduled" {
					// Wait for holder replay so this exercises the wake-only
					// path, not the earlier-work guard during adoption.
					select {
					case <-h.running(sid).caughtUp:
					case <-ctx(t).Done():
						t.Fatal("holder replay did not complete")
					}
					h.agent.retireDone()
					h.agent.mu.Lock()
					retiring := h.agent.procs[sid].retire
					h.agent.mu.Unlock()
					if retiring {
						t.Fatal("scheduled process still carrying work")
					}
					if h.wakes() != wake {
						t.Fatal("missing inherited wakeup")
					}
				}
				if window == 0 && pair[1] < 1000000 {
					if held, err := h.agent.Held(ctx(t), h.ref); !held || !errors.Is(err, errCarriesWork) {
						t.Errorf("unverified window needs a bounded wait: %v, %v", held, err)
					}
					if _, err := h.turn(ctx(t), "after"); !errors.Is(err, errCarriesWork) || h.launches() != 1 || h.wakes() != wake {
						t.Fatalf("unsafe dispatch or lost work: %v", err)
					}
					if kind == "scheduled" {
						h.running(sid).setWakeups([]byte(`{"session_crons":[]}`))
					}
					h.agent.PruneAround(known(false))
					h.agent.retireDone()
					if got, err := h.turn(ctx(t), "after"); err != nil || !replied(got, "after") || h.launches() != 2 ||
						strings.Count(strings.Join(h.transcript(), "\n"), "user:after") != 1 {
						t.Fatalf("expected one delivery after restart: %v, launches %d", err, h.launches())
					}
					return
				}
				if held, err := h.agent.Held(ctx(t), h.ref); err != nil || held {
					t.Fatalf("new message held after upgrade: %v, %v", held, err)
				}
				if got, err := h.turn(ctx(t), "after"); err != nil || !replied(got, "after") {
					t.Fatalf("message not delivered: %v", err)
				}
				if h.launches() != 1 || kind == "scheduled" && h.wakes() != wake {
					t.Fatalf("lost inherited work: launches %d, wakeup %q", h.launches(), h.wakes())
				}
			})
		}
	}
}

func TestCompactUpgradeStillReplacesChangedProvider(t *testing.T) {
	h := newHarness(t)
	h.ref.Provider = &app.Provider{ID: "first", Bridged: true, BaseURL: "http://127.0.0.1:1", ContextWindow: 200000}
	if _, err := h.turn(ctx(t), "before"); err != nil {
		t.Fatal(err)
	}
	h.ref.Provider = &app.Provider{ID: "second", Bridged: true, BaseURL: "http://127.0.0.1:2", ContextWindow: 200000}
	if _, err := h.turn(ctx(t), "after"); err != nil {
		t.Fatal(err)
	}
	if h.launches() != 2 {
		t.Fatal("reused a different provider")
	}
}

func TestCompactUpgradeKeepsCapacityOutOfUserWindow(t *testing.T) {
	t.Setenv("CLAUDE_CODE_AUTO_COMPACT_WINDOW", "125000")
	t.Setenv("CLAUDE_CODE_DISABLE_1M_CONTEXT", "0")
	p := &app.Provider{ID: "example", Bridged: true, ContextWindow: 200000}
	got := environmentFor(app.SessionRef{Provider: p})
	if got.err != nil || got.identity == "" || got.digest == oldWindowDigest(t, *p) {
		t.Fatal("expected separate identity and effective launch settings")
	}
	want, err := providerEnv(os.Environ(), p)
	if err != nil || !slices.Equal(slices.Sorted(slices.Values(want)), slices.Sorted(slices.Values(got.vars))) {
		t.Fatal("launch environment differs from provider settings")
	}
	if slices.Contains(got.vars, "CLAUDE_CODE_AUTO_COMPACT_WINDOW=200000") ||
		!slices.Contains(got.vars, "CLAUDE_CODE_MAX_CONTEXT_TOKENS=200000") ||
		!slices.Contains(got.vars, "CLAUDE_CODE_DISABLE_1M_CONTEXT=1") {
		t.Fatal("holder capacity representation escaped into the launch")
	}
}
