package claude

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
)

func TestCompactDispatchWithoutQuietWait(t *testing.T) {
	if retireQuiet != 30*time.Second {
		t.Fatal("exercise the production quiet period")
	}
	for _, tc := range []struct {
		name          string
		before, after int64
	}{
		{"smaller", 1000000, 128000},
		{"learned", 0, 128000},
		{"larger", 128000, 1000000},
		{"provider", 128000, 128000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			h.agent.PruneAround(known(false))
			p := secretProvider(t, apppb.ProviderKind_PROVIDER_KIND_ENDPOINT, "synthetic")
			p.Bridged, p.ContextWindow = true, tc.before
			h.ref.Provider = p
			if _, err := h.turn(ctx(t), "first"); err != nil {
				t.Fatal(err)
			}
			p.ContextWindow = tc.after
			switch tc.name {
			case "smaller", "larger":
				h.ref.Model = "another"
			case "provider":
				p.ID = "other"
			}
			for _, prompt := range []string{"next", "again"} {
				if held, err := h.agent.Held(ctx(t), h.ref); held || err != nil {
					t.Fatalf("quiet period held a prompt: %v", err)
				}
				if _, err := h.turn(ctx(t), prompt); err != nil {
					t.Fatal(err)
				}
			}
			log := h.logLines()
			want := `"CLAUDE_CODE_AUTO_COMPACT_WINDOW":"` + strconv.FormatInt(tc.after, 10) + `"`
			if h.launches() != 2 || !strings.Contains(log[len(log)-1], want) {
				t.Fatalf("expected one restart with window %d, launches %d", tc.after, h.launches())
			}
		})
	}
}

func TestCompactDispatchUnsafeShrink(t *testing.T) {
	for _, state := range []string{"busy", "unknown", "wake", "learned"} {
		t.Run(state, func(t *testing.T) {
			h := newHarness(t)
			h.agent.PruneAround(func(string) (bool, bool) { return state == "busy" || state == "learned", state != "unknown" })
			p := secretProvider(t, apppb.ProviderKind_PROVIDER_KIND_ENDPOINT, "synthetic")
			p.Bridged, p.ContextWindow = true, 1000000
			h.ref.Provider = p
			h.ref.IdleCompact, h.ref.IdleCompactThreshold = true, 300000
			if state == "learned" {
				t.Setenv(nativeWindow, "")
				p.ContextWindow = 0
				h.ref.IdleCompact, h.ref.IdleCompactThreshold = false, 0
			}
			prompt := "first"
			if state == "wake" {
				prompt = "cron"
			}
			if _, err := h.turn(ctx(t), prompt); err != nil {
				t.Fatal(err)
			}
			p.ContextWindow = 128000
			if state != "learned" {
				h.ref.Model, h.ref.IdleCompactThreshold = "another", 85000
			}
			if held, _ := h.agent.Held(ctx(t), h.ref); !held {
				t.Error("released to a process with an unsafe window")
			}
			if _, err := h.turn(ctx(t), "blocked"); !errors.Is(err, errCarriesWork) || h.launches() != 1 {
				t.Fatalf("unsafe dispatch: %v, launches %d", err, h.launches())
			}
			if state == "wake" {
				if h.wakes() == "" {
					t.Fatal("lost wakeup")
				}
				h.running(sid).setWakeups([]byte(`{"session_crons":[]}`))
			}
			h.agent.PruneAround(known(false))
			h.agent.retireDone()
			if state == "busy" || state == "learned" {
				if held, _ := h.agent.Held(ctx(t), h.ref); !held {
					t.Error("released before the last task's completion could wake the process")
				}
				h.agent.mu.Lock()
				cur := h.agent.procs[sid]
				cur.doneSince = time.Now().Add(-2 * retireQuiet)
				cur.proc.heard.Store(cur.doneSince.UnixNano())
				h.agent.mu.Unlock()
			}
			if held, err := h.agent.Held(ctx(t), h.ref); held || err != nil {
				t.Fatalf("still held: %v", err)
			}
			if _, err := h.turn(ctx(t), "ready"); err != nil || h.launches() != 2 {
				t.Fatalf("did not resume with smaller window: %v", err)
			}
		})
	}
}

func TestCompactDispatchProjectSettings(t *testing.T) {
	for _, tc := range []struct{ name, user, project, local, want string }{
		{"project", `{}`, `{"env":{"CLAUDE_CODE_AUTO_COMPACT_WINDOW":"110000"}}`, `{}`, "110000"},
		{"local", `{}`, `{"autoCompactWindow":120000}`, `{"autoCompactWindow":110000}`, "110000"},
		{"local overrides", `{"autoCompactWindow":105000}`, `{"autoCompactWindow":110000}`, `{"autoCompactWindow":180000}`, "128000"},
		{"env before top level", `{"env":{"CLAUDE_CODE_AUTO_COMPACT_WINDOW":"120000"}}`, `{}`, `{"autoCompactWindow":110000}`, "120000"},
		{"escaped", `{}`, `{}`, `{"env":{"CLAUDE_CODE_AUTO_COMPACT_WINDOW":"  \u0031\u00310000 "}}`, "110000"},
		{"local env", `{"env":{"CLAUDE_CODE_AUTO_COMPACT_WINDOW":"107000"}}`, `{"env":{"CLAUDE_CODE_AUTO_COMPACT_WINDOW":"109000"}}`, `{"env":{"CLAUDE_CODE_AUTO_COMPACT_WINDOW":"115000"}}`, "115000"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			config, cwd := t.TempDir(), t.TempDir()
			t.Setenv("CLAUDE_CONFIG_DIR", config)
			t.Setenv(nativeWindow, "")
			writeSettings(t, config, tc.user)
			dir := filepath.Join(cwd, ".claude")
			writeSettings(t, dir, tc.project)
			if err := os.WriteFile(filepath.Join(dir, "settings.local.json"), []byte(tc.local), 0600); err != nil {
				t.Fatal(err)
			}
			got := environmentFor(app.SessionRef{Provider: &app.Provider{ContextWindow: 128000}, Cwd: cwd})
			if got.err != nil || got.fallback[nativeWindow] != tc.want {
				t.Fatalf("window %s, want %s: %v", got.fallback[nativeWindow], tc.want, got.err)
			}
		})
	}
}

func TestCompactDispatchEmptyHelper(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", dir)
	first := environmentFor(app.SessionRef{})
	for _, data := range []string{`{"apiKeyHelper":null}`, `{"apiKeyHelper":""}`, `{"apiKeyHelper":"  "}`} {
		writeSettings(t, dir, data)
		got := environmentFor(app.SessionRef{})
		if got.err != nil || got.settingsLogin || got.identity != first.identity {
			t.Fatalf("empty helper changed login: %s", data)
		}
	}
}

func TestCompactDispatchLowerWindowAlreadyFits(t *testing.T) {
	h := newHarness(t)
	h.agent.PruneAround(known(true))
	t.Setenv(nativeWindow, "110000")
	p := secretProvider(t, apppb.ProviderKind_PROVIDER_KIND_ENDPOINT, "synthetic")
	p.Bridged, p.ContextWindow = true, 1000000
	h.ref.Provider = p
	if _, err := h.turn(ctx(t), "first"); err != nil {
		t.Fatal(err)
	}
	p.ContextWindow = 128000
	if _, err := h.turn(ctx(t), "fits"); err != nil || h.launches() != 1 {
		t.Fatalf("a lower window should keep the process: %v", err)
	}
}

// A task can disappear from both lists before the completion turn begins.
func TestCompactDispatchTaskCompletion(t *testing.T) {
	for _, kind := range []string{"inherited", "local"} {
		t.Run(kind, func(t *testing.T) {
			h := heldHarness(t)
			h.agent.PruneAround(known(false))
			p := secretProvider(t, apppb.ProviderKind_PROVIDER_KIND_ENDPOINT, "synthetic")
			p.Bridged, p.ContextWindow = true, 200000
			h.ref.Provider = p
			if _, err := h.turn(ctx(t), "monitor-wake"); err != nil {
				t.Fatal(err)
			}
			h.ref.Native = native(h.ref)
			if kind == "inherited" {
				saveOldTag(t, h)
				h.agent.Detach()
				h.agent = h.nextNode()
				h.agent.PruneAround(known(false))
			} else {
				h.ref.IdleCompact = true
			}
			woke := wokeOf(h)
			proc := h.running(sid)
			if proc == nil || !proc.hasTasks() {
				t.Fatal("missing monitor")
			}
			if _, err := proc.control(ctx(t), map[string]any{"subtype": "stop_task", "task_id": "watch"}); err != nil {
				t.Fatal(err)
			}
			h.agent.retireDone()
			if proc.hasTasks() || proc.isAwake() || !proc.caughtUpNow() {
				t.Fatal("expected an empty task list before the wakeup")
			}
			if got, err := h.turn(ctx(t), "next"); err != nil || !replied(got, "next") || h.launches() != 1 {
				t.Fatalf("lost the process before task notification: %v, launches %d", err, h.launches())
			}
			if _, err := proc.control(ctx(t), map[string]any{"subtype": "fire"}); err != nil {
				t.Fatal(err)
			}
			awaitWoke(t, woke)
			r := &recorder{h: h}
			if err := h.agent.FollowWoken(ctx(t), h.ref, r); err != nil || !replied(r.got, "news") {
				t.Fatalf("lost completion: %v", err)
			}
			log := strings.Join(h.transcript(), "\n")
			if strings.Count(log, "user:next") != 1 || strings.Count(log, "user:news") != 1 || h.agent.Awake(h.ref) {
				t.Fatal("expected one delivery and one wakeup")
			}
		})
	}
}

func TestCompactDispatchSettingsKeys(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", dir)
	initial := environmentFor(app.SessionRef{})
	writeSettings(t, dir, `{"env":{"ANTHROPIC_BASE_URL":null,"ANTHROPIC_AUTH_TOKEN":"","ANTHROPIC_API_KEY":"  "}}`)
	if got := environmentFor(app.SessionRef{}); got.settingsLogin || got.identity != initial.identity {
		t.Error("empty login values changed the identity")
	}
	writeSettings(t, dir, `{"env":{"CLAUDE_CODE_AUTO_COMPACT_WINDOW":"110000","claude_code_auto_compact_window":"120000"}}`)
	settings := readUserSettings([]string{"CLAUDE_CONFIG_DIR=" + dir})
	for range 64 {
		if got := unmanagedWindow(128000, nil, settings, ""); got != "110000" {
			t.Fatalf("canonical window lost to a case variant: %s", got)
		}
	}
}

const variantWindows = `{"env":{"Claude_CODE_AUTO_COMPACT_WINDOW":"110000","claude_code_auto_compact_window":"180000"}}`

func TestCompactDispatchWindowCase(t *testing.T) {
	dir := t.TempDir()
	writeSettings(t, dir, variantWindows)
	settings := readUserSettings([]string{"CLAUDE_CONFIG_DIR=" + dir})
	want := "200000"
	if runtime.GOOS == "windows" {
		want = "110000"
	}
	if got := unmanagedWindow(200000, []string{"Claude_CODE_AUTO_COMPACT_WINDOW=110000"}, userSettings{}, ""); got != want {
		t.Errorf("inherited window %s, want %s", got, want)
	}
	if got := unmanagedWindow(200000, nil, settings, ""); got != want {
		t.Errorf("settings window %s, want %s", got, want)
	}
}

func TestCompactDispatchWindowCaseAfterTask(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("environment names are case insensitive on Windows")
	}
	h := newHarness(t)
	h.agent.PruneAround(known(false))
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	t.Setenv(nativeWindow, "200000")
	writeSettings(t, filepath.Join(h.ref.Cwd, ".claude"), variantWindows)
	p := secretProvider(t, apppb.ProviderKind_PROVIDER_KIND_ENDPOINT, "synthetic")
	p.Bridged = true
	h.ref.Provider = p
	if _, err := h.turn(ctx(t), "monitor-window"); err != nil {
		t.Fatal(err)
	}
	proc := h.running(sid)
	if !h.logged("window 200000")() || !proc.hasTasks() {
		t.Fatal("expected a monitor in a process started with a 200000 window")
	}
	if proc.window != 200000 {
		t.Errorf("child received 200000 but recorded %d", proc.window)
	}
	p.ContextWindow = 128000
	if launch := environmentFor(h.ref); launch.err != nil || launch.fallback[nativeWindow] != "128000" {
		t.Fatalf("wrong window for a fresh launch: %q, %v", launch.fallback[nativeWindow], launch.err)
	}
	if _, err := proc.control(ctx(t), map[string]any{"subtype": "stop_task", "task_id": "watch"}); err != nil {
		t.Fatal(err)
	}
	if proc.hasTasks() || proc.isAwake() {
		t.Fatal("expected the interval before the completion wakeup")
	}
	if held, err := h.agent.Held(ctx(t), h.ref); !held || !errors.Is(err, errCarriesWork) {
		t.Errorf("unsafe window was not held: %v, %v", held, err)
	}
	if _, err := h.turn(ctx(t), "next"); !errors.Is(err, errCarriesWork) || h.launches() != 1 {
		t.Fatalf("unsafe dispatch during task grace: %v, launches %d", err, h.launches())
	}
}
