package claude

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/apppb"
	"github.com/openvandra/vandra/internal/bridge"
)

func TestEngineReadsOpeningSnapshots(t *testing.T) {
	for _, tc := range []struct {
		name                        string
		git, worktree, empty, large bool
	}{
		{name: "repository", git: true}, {name: "worktree", git: true, worktree: true},
		{name: "empty_details", empty: true}, {name: "large_prompt", large: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			snapshot := map[string]any{"workingDirectory": "/probe", "isGitRepo": tc.git, "isWorktree": tc.worktree, "additionalWorkingDirectories": []string{}, "platform": "linux", "shell": "sh", "osVersion": "Linux"}
			if tc.empty {
				snapshot["shell"], snapshot["osVersion"] = "", ""
			}
			var buf bytes.Buffer
			enc := json.NewEncoder(&buf)
			_ = enc.Encode(map[string]any{"type": "user"})
			if tc.large {
				_ = enc.Encode(map[string]any{"type": "attachment", "attachment": map[string]any{"type": "prompt_snapshot", "text": strings.Repeat("x", 1<<20)}})
			}
			_ = enc.Encode(map[string]any{"type": "attachment", "attachment": map[string]any{"type": "environment", "snapshot": snapshot}})
			_ = enc.Encode(map[string]any{"type": "api-request"})
			path := filepath.Join(t.TempDir(), "opening")
			if err := os.WriteFile(path, buf.Bytes(), 0600); err != nil {
				t.Fatal(err)
			}
			o, done := readOpening(path)
			if !done || o == nil {
				t.Fatal("usable snapshot rejected")
			}
			var att struct {
				Snapshot map[string]any
				Changes  []string
			}
			if err := json.Unmarshal(o.privateEnvironment("/run"), &att); err != nil {
				t.Fatal(err)
			}
			if att.Changes == nil || len(att.Changes) != 0 || att.Snapshot["isGitRepo"] != tc.git || att.Snapshot["isWorktree"] != tc.worktree || att.Snapshot["shell"] != snapshot["shell"] || att.Snapshot["osVersion"] != snapshot["osVersion"] {
				t.Fatal("private comparison lost the real host fields")
			}
		})
	}
}

func TestEngineOpeningFailure(t *testing.T) {
	for _, mode := range []string{"exit", "invalid", "private"} {
		t.Run(mode, func(t *testing.T) {
			a := newEngine(t)
			a.probed = &probeResult{account: &apppb.AgentAccount{Label: "Synthetic"}}
			turn := &apppb.BridgeTurn{Conversation: "test", Items: []*apppb.BridgeItem{user("private question")}}
			first := serve(t, a, turn)
			if first.native == nil {
				t.Fatal("missing checkpoint")
			}
			a.closeAllRuns()
			clear(a.openings)
			turn.Native = first.native
			turn.Items = append(turn.Items, assistant(first.text), user("continue"))
			id := bindingID(first.native)
			dir := filepath.Join(a.keptStore().dir(id), "project")
			if err := os.MkdirAll(dir, 0700); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, id+".jsonl")
			if err := os.WriteFile(path, first.native.Data, 0600); err != nil {
				t.Fatal(err)
			}
			trace := filepath.Join(t.TempDir(), "count")
			t.Setenv("FAKE_PROBE_TRACE", trace)
			t.Setenv("FAKE_PROBE_MODE", mode)
			var logs bytes.Buffer
			defer slog.SetDefault(slog.Default())
			slog.SetDefault(slog.New(bridge.FilterDiagnostics(slog.NewTextHandler(&logs, nil))))
			ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
			defer cancel()
			var failure *apppb.BridgeError
			err := a.Serve(ctx, callerA, nil, turn, func(e *apppb.BridgeEvent) error { failure = e.GetError(); return nil })
			if ctx.Err() != nil {
				t.Error("probe waited for the deadline")
			}
			if err == nil && failure == nil {
				t.Error("unsafe launch accepted")
			}
			if count, _ := os.ReadFile(trace); string(count) != "." {
				t.Errorf("probe ran %d times", len(count))
			}
			if data, _ := os.ReadFile(path); !bytes.Equal(data, first.native.Data) {
				t.Error("probe failure removed the checkpoint")
			}
			if s := logs.String(); !strings.Contains(s, "bridge opening failed") || !strings.Contains(s, "reason=probe_"+mode) || strings.Contains(s, "private question") || strings.Contains(s, a.Engine) {
				t.Error("missing safe diagnostic")
			}
			t.Setenv("FAKE_PROBE_MODE", "")
			if got := serve(t, a, turn); !bytes.HasPrefix(got.native.GetData(), first.native.Data) {
				t.Error("could not resume after probe recovery")
			}
		})
	}
}

func TestEngineProbeIsIndependentOfLogin(t *testing.T) {
	a := newEngine(t)
	a.EngineOnly = true
	t.Setenv("FAKE_PROBE_MODE", "login")
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	t.Setenv("FAKE_LOGIN_CONFIG", os.Getenv("CLAUDE_CONFIG_DIR"))
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "synthetic-login")
	for _, key := range []string{"http_proxy", "https_proxy", "no_proxy", "all_proxy", "ANTHROPIC_VERTEX_BASE_URL", "ANTHROPIC_FOUNDRY_BASE_URL"} {
		t.Setenv(key, "synthetic-route")
	}
	turn := &apppb.BridgeTurn{Items: []*apppb.BridgeItem{user("check login")}}
	if got := serve(t, a, turn); got.err.GetKind() != apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_AUTH {
		t.Fatal("lost the real run's authentication failure")
	}
}

func TestEngineConcurrentOpening(t *testing.T) {
	a := newEngine(t)
	trace := filepath.Join(t.TempDir(), "count")
	t.Setenv("FAKE_PROBE_TRACE", trace)
	t.Setenv("FAKE_PROBE_MODE", "slow")
	root, err := engineRoot(a.Engine)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 5 {
		wg.Go(func() {
			if _, err := a.openingFor(t.Context(), nil, &apppb.BridgeTurn{}, "claude-fake", root); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if count, _ := os.ReadFile(trace); string(count) != "." {
		t.Fatalf("ran %d concurrent probes", len(count))
	}
}
