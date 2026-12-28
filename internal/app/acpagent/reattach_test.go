//go:build !windows

package acpagent

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/acp"
	"github.com/openvandra/vandra/internal/app/internal/agentprocess"
	"github.com/openvandra/vandra/internal/app/internal/fakeacp"
	"github.com/openvandra/vandra/internal/apppb"
)

func shortTempDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "vh-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func heldAgent(t *testing.T, pluginDir, holdsDir string, o fakeacp.Options) *Agent {
	t.Helper()
	t.Setenv("GORACE", withFastRaceExit(os.Getenv("GORACE")))
	b, _ := json.Marshal(o)
	a, err := New(ctx(t), Config{
		Name:    "Fake",
		Lazy:    true,
		Command: acp.Command{Path: os.Args[0], Env: fakeChildEnv(fakeEnv + "=" + string(b))},
		Dir:     pluginDir,
		Version: "1.2.3",
		Holds:   holdsDir,
		Holder:  []string{os.Args[0], "agent-hold"},
	})
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func waitUntil(t *testing.T, cond func() bool, msg string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for " + msg)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestTurnRunningAcrossDetachResumesAndCompletes(t *testing.T) {
	for _, effort := range []string{"", "low", "high"} {
		t.Run("effort="+effort, func(t *testing.T) { runAcrossDetach(t, effort, false) })
	}
}

func TestCompactionAcrossDetachStillChecksResumedModel(t *testing.T) {
	runAcrossDetach(t, "", true)
}

func TestRestoreOversizedPendingModels(t *testing.T) {
	open := newOpenSessions()
	open.restore("s", keptSession{NamedModels: true, PendingModels: make([]string, app.MaxOfferedModels+1)})
	if got := open.snapshot()["s"].PendingModels; got == nil || len(got) != 0 {
		t.Fatalf("restored pending choices = %d, want a non-nil empty list", len(got))
	}
	if open.rejectResumedModel("s", "absent", false) {
		t.Fatal("rejected a saved model using an oversized holder list")
	}
}

func runAcrossDetach(t *testing.T, effort string, compact bool) {
	pluginDir := t.TempDir()
	holdsDir := shortTempDir(t)
	agentDir := t.TempDir()
	gate := filepath.Join(t.TempDir(), "go")
	seed := fake(t, fakeacp.Options{Dir: agentDir, Models: []string{"saved"}})
	seed.ModelOption, seed.EffortOption = "model", "thought_level"
	s := app.SessionRef{ID: "v1", Cwd: t.TempDir(), Model: "saved", Effort: "low"}
	out := &output{}
	if err := seed.Turn(ctx(t), s, app.Prompt{Text: "seed"}, out); err != nil {
		t.Fatal(err)
	}
	seed.Close()
	s.Native, s.Effort = out.bound, effort

	start := func() *Agent {
		a := heldAgent(t, pluginDir, holdsDir, fakeacp.Options{Dir: agentDir})
		a.ModelOption, a.EffortOption, a.CheckResumedModel = "model", "thought_level", true
		return a
	}
	a1 := start()
	// Another session reported a different default.
	a1.DefaultEffort = func(string) (string, bool) { return "high", true }
	var config []acp.ConfigOption
	a1.Setup = func(setup acp.SessionSetup, _ bool) { config = setup.ConfigOptions }
	a1.Config = func(opts []acp.ConfigOption) { config = opts }
	out1 := &output{}
	turnCtx, detach := context.WithCancelCause(ctx(t))
	errc := make(chan error, 1)
	go func() {
		if compact {
			errc <- a1.CompactWith(turnCtx, s, out1, "gate "+gate)
			return
		}
		errc <- a1.Turn(turnCtx, s, app.Prompt{Text: "gate " + gate}, out1)
	}()

	waitUntil(t, func() bool {
		return strings.Contains(summary(liveOf(out1)), "agent:Before")
	}, "initial streamed output")

	if compact {
		// The first named choices arrive after the holder saved the prompt.
		a1.Update(acp.SessionNotification{SessionID: s.Native, Update: acp.SessionUpdate{
			SessionUpdate: acp.UpdateConfig,
			ConfigOptions: []acp.ConfigOption{{ID: "model", CurrentValue: []byte(`"saved"`), Options: acp.ConfigValues{{Value: "other"}}}},
		}})
	}

	detach(app.ErrDetached)
	if err := <-errc; !errors.Is(err, app.ErrDetached) {
		t.Fatalf("first turn ended with %v, want ErrDetached", err)
	}
	a1.Detach()

	a2 := start()
	defer a2.Close()
	out2 := &output{}
	reattachErr := make(chan error, 1)
	go func() { reattachErr <- a2.Reattach(ctx(t), s, out2) }()

	waitUntil(t, func() bool {
		a2.mu.Lock()
		defer a2.mu.Unlock()
		return a2.proc != nil
	}, "reattach to adopt holder")

	if err := os.WriteFile(gate, []byte("go"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := <-reattachErr; err != nil {
		t.Fatalf("reattach: %v", err)
	}
	if compact {
		out := &output{}
		if err := a2.Turn(ctx(t), s, app.Prompt{Text: "next"}, out); !errors.Is(err, app.ErrModelUnavailable) || out.applied {
			t.Fatalf("removed model after held compaction: err=%v applied=%v", err, out.applied)
		}
		if _, _, n := readFakeSession(t, agentDir, s.Native); n != 2 {
			t.Fatalf("native turns=%d, want seed and compaction only", n)
		}
		return
	}
	want := "user:gate " + gate + " | thought:Thinking | agent:Before After | usage"
	if got := summary(items(t, a2, s)); got != want {
		t.Fatalf("transcript = %q, want %q", got, want)
	}
	if got := summary(liveOf(out2)); !strings.Contains(got, "agent:Before After") {
		t.Fatalf("reattached live output = %q", got)
	}
	check := func(turns int) {
		t.Helper()
		want := effort
		if want == "" {
			want = "low"
		}
		if model, got, n := readFakeSession(t, agentDir, s.Native); model != s.Model || got != want || n != turns {
			t.Fatalf("native model=%q effort=%q turns=%d, want saved/%s/%d", model, got, n, want, turns)
		}
	}
	check(2)
	a2.Update(acp.SessionNotification{SessionID: s.Native, Update: acp.SessionUpdate{SessionUpdate: acp.UpdateConfig, ConfigOptions: config}})
	if err := a2.CompactWith(ctx(t), s, &output{}, "/compact"); err != nil {
		t.Fatal(err)
	}
	check(3)
	// Follow-up turn continues on the adopted process.
	if err := a2.Turn(ctx(t), s, app.Prompt{Text: "next"}, &output{}); err != nil {
		t.Fatalf("follow-up turn: %v", err)
	}
	check(4)
	if got := summary(items(t, a2, s)); !strings.HasSuffix(got, "user:next | thought:Thinking | agent:Heard: next | usage") {
		t.Fatalf("follow-up transcript = %q", got)
	}
}

func TestTurnFinishedWhileDetachedIsReportedOnce(t *testing.T) {
	pluginDir := t.TempDir()
	holdsDir := shortTempDir(t)
	agentDir := t.TempDir()
	gate := filepath.Join(t.TempDir(), "go")
	opts := fakeacp.Options{Dir: agentDir}

	a1 := heldAgent(t, pluginDir, holdsDir, opts)
	out1 := &output{}
	s := app.SessionRef{ID: "v1", Cwd: t.TempDir()}
	turnCtx, detach := context.WithCancelCause(ctx(t))
	errc := make(chan error, 1)
	go func() { errc <- a1.Turn(turnCtx, s, app.Prompt{Text: "gate " + gate}, out1) }()

	waitUntil(t, func() bool {
		return strings.Contains(summary(liveOf(out1)), "agent:Before")
	}, "initial streamed output")

	detach(app.ErrDetached)
	if err := <-errc; !errors.Is(err, app.ErrDetached) {
		t.Fatalf("detach: %v", err)
	}
	a1.Detach()
	s.Native = out1.bound

	// Let the held agent finish while no plugin is attached.
	if err := os.WriteFile(gate, []byte("go"), 0o600); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, func() bool {
		b, err := os.ReadFile(filepath.Join(agentDir, "sessions.json"))
		return err == nil && strings.Contains(string(b), "Before After")
	}, "agent finishing while detached")

	a2 := heldAgent(t, pluginDir, holdsDir, opts)
	defer a2.Close()
	if err := a2.Reattach(ctx(t), s, &output{}); err != nil {
		t.Fatalf("reattach: %v", err)
	}
	want := "user:gate " + gate + " | thought:Thinking | agent:Before After | usage"
	if got := summary(items(t, a2, s)); got != want {
		t.Fatalf("transcript = %q, want %q", got, want)
	}
	// A second Reattach reports no turn.
	if err := a2.Reattach(ctx(t), s, &output{}); !errors.Is(err, app.ErrNoTurn) {
		t.Fatalf("second reattach = %v, want ErrNoTurn", err)
	}
}

func TestHolderWithNothingToHoldGoesAway(t *testing.T) {
	t.Run("idle detach ends holder", func(t *testing.T) {
		pluginDir := t.TempDir()
		holdsDir := shortTempDir(t)
		a := heldAgent(t, pluginDir, holdsDir, fakeacp.Options{Dir: t.TempDir()})
		if err := a.Turn(ctx(t), app.SessionRef{ID: "v1", Cwd: t.TempDir()}, app.Prompt{Text: "hi"}, &output{}); err != nil {
			t.Fatal(err)
		}
		sock, err := a.socket()
		if err != nil {
			t.Fatal(err)
		}
		a.Detach()
		waitUntil(t, func() bool {
			h, err := agentprocess.Attach(ctx(t), sock)
			if err == nil {
				h.Release()
				return false
			}
			return errors.Is(err, agentprocess.ErrNotHeld)
		}, "idle holder to exit")
	})

	t.Run("holder without sent prompt goes away on reattach", func(t *testing.T) {
		pluginDir := t.TempDir()
		holdsDir := shortTempDir(t)
		opts := fakeacp.Options{Dir: t.TempDir()}
		a1 := heldAgent(t, pluginDir, holdsDir, opts)
		p, err := a1.process(ctx(t))
		if err != nil {
			t.Fatal(err)
		}
		// Simulate a plugin that crashed or detached with an empty active turn tag.
		sock, err := a1.socket()
		if err != nil {
			t.Fatal(err)
		}
		b, _ := json.Marshal(heldTag{Init: p.init, Turns: map[string]keptTurn{"v1": {Native: "s1", PromptID: 99}}})
		if err := p.p.Held().SetTag(b); err != nil {
			t.Fatal(err)
		}
		p.p.Detach()

		a2 := heldAgent(t, pluginDir, holdsDir, opts)
		defer a2.Close()
		if err := a2.Reattach(ctx(t), app.SessionRef{ID: "v1", Native: "s1"}, &output{}); !errors.Is(err, app.ErrNoTurn) {
			t.Fatalf("reattach = %v, want ErrNoTurn", err)
		}
		waitUntil(t, func() bool {
			h, err := agentprocess.Attach(ctx(t), sock)
			if err == nil {
				h.Release()
				return false
			}
			return errors.Is(err, agentprocess.ErrNotHeld)
		}, "empty holder to exit")
	})
}

func TestPendingPermissionAcrossDetachAskedAndAnsweredOnce(t *testing.T) {
	pluginDir := t.TempDir()
	holdsDir := shortTempDir(t)
	agentDir := t.TempDir()
	opts := fakeacp.Options{Dir: agentDir}

	a1 := heldAgent(t, pluginDir, holdsDir, opts)
	out1 := &output{asked: make(chan *apppb.Request, 4)}
	s := app.SessionRef{ID: "v1", Cwd: t.TempDir()}
	turnCtx, detach := context.WithCancelCause(ctx(t))
	errc := make(chan error, 1)
	go func() { errc <- a1.Turn(turnCtx, s, app.Prompt{Text: "run ls"}, out1) }()

	reqBefore := <-out1.asked
	detach(app.ErrDetached)
	if err := <-errc; !errors.Is(err, app.ErrDetached) {
		t.Fatalf("detach: %v", err)
	}
	a1.Detach()
	s.Native = out1.bound

	if b, err := os.ReadFile(filepath.Join(agentDir, "answers.log")); err == nil && len(b) > 0 {
		t.Fatalf("agent received answer on detach: %q", b)
	}

	var askCount atomic.Int32
	out2 := &output{
		asked: make(chan *apppb.Request, 4),
		answer: func(*apppb.Request) app.Answer {
			askCount.Add(1)
			return app.Answer{Option: "allow"}
		},
	}
	a2 := heldAgent(t, pluginDir, holdsDir, opts)
	defer a2.Close()
	if err := a2.Reattach(ctx(t), s, out2); err != nil {
		t.Fatalf("reattach: %v", err)
	}
	reqAfter := <-out2.asked
	if reqAfter.GetId() != reqBefore.GetId() {
		t.Fatalf("reasked id = %q, want %q", reqAfter.GetId(), reqBefore.GetId())
	}
	if askCount.Load() != 1 || len(out2.asked) != 0 {
		t.Fatalf("asked %d times (extra queued %d), want 1", askCount.Load(), len(out2.asked))
	}
	b, err := os.ReadFile(filepath.Join(agentDir, "answers.log"))
	if err != nil {
		t.Fatal(err)
	}
	answers := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(answers) != 1 {
		t.Fatalf("agent received %d answers (%q), want 1", len(answers), b)
	}
	if got := summary(items(t, a2, s)); !strings.Contains(got, "call:ls | result:ran: ls | agent:Ran it.") {
		t.Fatalf("transcript = %q", got)
	}
}

type detachToolOutput struct {
	output
	onCall func(ctx context.Context, name string, args json.RawMessage) (string, error)
}

func (o *detachToolOutput) Call(ctx context.Context, name string, args json.RawMessage) (string, error) {
	return o.onCall(ctx, name, args)
}

func TestMCPToolCallSurvivesDetachAndReattach(t *testing.T) {
	pluginDir := t.TempDir()
	holdsDir := shortTempDir(t)
	agentDir := t.TempDir()
	gate := filepath.Join(t.TempDir(), "go")
	opts := fakeacp.Options{Dir: agentDir}
	tools := []app.Tool{{Name: "echo", Description: "Synthetic echo", Schema: json.RawMessage(`{"type":"object"}`)}}

	a1 := heldAgent(t, pluginDir, holdsDir, opts)
	turnCtx, detach := context.WithCancelCause(ctx(t))
	out1 := &detachToolOutput{
		onCall: func(context.Context, string, json.RawMessage) (string, error) {
			t.Error("tool should not be dispatched before gate opens")
			return "", nil
		},
	}
	s := app.SessionRef{ID: "v1", Cwd: t.TempDir(), Tools: tools}
	errc := make(chan error, 1)
	go func() { errc <- a1.Turn(turnCtx, s, app.Prompt{Text: "mcp-gate " + gate + " echo"}, out1) }()

	waitUntil(t, func() bool {
		return strings.Contains(summary(liveOf(&out1.output)), "agent:Before")
	}, "initial output before MCP call")

	detach(app.ErrDetached)
	if err := <-errc; !errors.Is(err, app.ErrDetached) {
		t.Fatalf("detach: %v", err)
	}
	a1.Detach()
	s.Native = out1.bound
	// Node's Reattach does not populate SessionRef.Tools; tools must come from the holder tag.
	s.Tools = nil

	// Release the gate while detached so BridgeMCP initiates tools/call before
	// a2 re-binds the socket (pre-dispatch reconnect).
	if err := os.WriteFile(gate, []byte("go"), 0o600); err != nil {
		t.Fatal(err)
	}

	var calls atomic.Int32
	out2 := &detachToolOutput{
		onCall: func(_ context.Context, name string, _ json.RawMessage) (string, error) {
			if name != "echo" {
				t.Errorf("unexpected tool %q", name)
			}
			calls.Add(1)
			return "after restart", nil
		},
	}
	a2 := heldAgent(t, pluginDir, holdsDir, opts)
	defer a2.Close()
	if err := a2.Reattach(ctx(t), s, out2); err != nil {
		t.Fatalf("reattach: %v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("reattached MCP calls = %d, want 1", calls.Load())
	}
	if got := summary(items(t, a2, s)); !strings.Contains(got, "after restart") {
		t.Fatalf("transcript = %q", got)
	}
}

func TestDispatchedMCPToolCallDoesNotReplayAcrossDetach(t *testing.T) {
	for _, tc := range []struct {
		name      string
		result    string
		wantInLog string
	}{
		{name: "interrupted on detach", result: "", wantInLog: "uncertain"},
		{name: "completed at detach", result: "done once", wantInLog: "done once"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pluginDir := t.TempDir()
			holdsDir := shortTempDir(t)
			agentDir := t.TempDir()
			opts := fakeacp.Options{Dir: agentDir}
			tools := []app.Tool{{Name: "echo", Description: "Synthetic echo", Schema: json.RawMessage(`{"type":"object"}`)}}

			var calls atomic.Int32
			a1 := heldAgent(t, pluginDir, holdsDir, opts)
			turnCtx, detach := context.WithCancelCause(ctx(t))
			out1 := &detachToolOutput{onCall: func(c context.Context, _ string, _ json.RawMessage) (string, error) {
				calls.Add(1)
				detach(app.ErrDetached)
				<-c.Done()
				if tc.result != "" {
					return tc.result, nil
				}
				return "", c.Err()
			}}
			s := app.SessionRef{ID: "v1", Cwd: t.TempDir(), Tools: tools}
			if err := a1.Turn(turnCtx, s, app.Prompt{Text: "mcp echo"}, out1); !errors.Is(err, app.ErrDetached) {
				t.Fatalf("detach: %v", err)
			}
			a1.Detach()
			s.Native = out1.bound
			s.Tools = nil

			out2 := &detachToolOutput{onCall: func(_ context.Context, _ string, _ json.RawMessage) (string, error) {
				calls.Add(1)
				return "replayed", nil
			}}
			a2 := heldAgent(t, pluginDir, holdsDir, opts)
			defer a2.Close()
			if err := a2.Reattach(ctx(t), s, out2); err != nil {
				t.Fatalf("reattach: %v", err)
			}
			if got := calls.Load(); got != 1 {
				t.Fatalf("total tool invocations across detach/reattach = %d, want 1", got)
			}
			if got := summary(items(t, a2, s)); !strings.Contains(got, tc.wantInLog) {
				t.Fatalf("transcript = %q, want substring %q", got, tc.wantInLog)
			}
		})
	}
}

// A turn left to the next Node goes on saying things before this plugin
// lets go of it: those are its own turn's, not one the agent began by
// itself, so this plugin does not stop it.
func TestATurnThinkingWhileDetachingIsNotStopped(t *testing.T) {
	pluginDir := t.TempDir()
	holdsDir := shortTempDir(t)
	gate := filepath.Join(t.TempDir(), "go")
	opts := fakeacp.Options{Dir: t.TempDir()}

	a1 := heldAgent(t, pluginDir, holdsDir, opts)
	out1 := &output{}
	s := app.SessionRef{ID: "v1", Cwd: t.TempDir()}
	turnCtx, detach := context.WithCancelCause(ctx(t))
	errc := make(chan error, 1)
	go func() { errc <- a1.Turn(turnCtx, s, app.Prompt{Text: "think " + gate}, out1) }()
	waitUntil(t, func() bool { return strings.Contains(summary(liveOf(out1)), "agent:Before") }, "the turn under way")
	detach(app.ErrDetached)
	if err := <-errc; !errors.Is(err, app.ErrDetached) {
		t.Fatalf("the turn ended with %v, want ErrDetached", err)
	}
	// The Node lets go of the plugin only once its turns have all ended;
	// the agent thinks on meanwhile.
	time.Sleep(300 * time.Millisecond)
	a1.Detach()
	s.Native = out1.bound

	a2 := heldAgent(t, pluginDir, holdsDir, opts)
	defer a2.Close()
	reattached := make(chan error, 1)
	go func() { reattached <- a2.Reattach(ctx(t), s, &output{}) }()
	waitUntil(t, func() bool {
		a2.mu.Lock()
		defer a2.mu.Unlock()
		return a2.proc != nil
	}, "reattach to adopt the holder")
	if err := os.WriteFile(gate, []byte("go"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := <-reattached; err != nil {
		t.Fatalf("the turn followed after the restart ended with %v", err)
	}
	if got := summary(items(t, a2, s)); !strings.HasSuffix(got, "agent: After | usage") || strings.Contains(got, "interrupt") {
		t.Fatalf("transcript = %q", got)
	}
}

func TestPlanFirstTurnAcrossDetachDoesNotDuplicatePlan(t *testing.T) {
	pluginDir := t.TempDir()
	holdsDir := shortTempDir(t)
	agentDir := t.TempDir()
	gate := filepath.Join(t.TempDir(), "go")
	opts := fakeacp.Options{Dir: agentDir}

	a1 := heldAgent(t, pluginDir, holdsDir, opts)
	out1 := &output{}
	s := app.SessionRef{ID: "v1", Cwd: t.TempDir()}
	turnCtx, detach := context.WithCancelCause(ctx(t))
	errc := make(chan error, 1)
	go func() { errc <- a1.Turn(turnCtx, s, app.Prompt{Text: "plan-gate " + gate}, out1) }()

	waitUntil(t, func() bool {
		return strings.Contains(summary(liveOf(out1)), "agent:Before")
	}, "initial plan and streamed output")

	detach(app.ErrDetached)
	if err := <-errc; !errors.Is(err, app.ErrDetached) {
		t.Fatalf("first turn ended with %v, want ErrDetached", err)
	}
	a1.Detach()
	s.Native = out1.bound

	a2 := heldAgent(t, pluginDir, holdsDir, opts)
	defer a2.Close()
	reattachErr := make(chan error, 1)
	go func() { reattachErr <- a2.Reattach(ctx(t), s, &output{}) }()

	waitUntil(t, func() bool {
		a2.mu.Lock()
		defer a2.mu.Unlock()
		return a2.proc != nil
	}, "reattach to adopt holder")

	if err := os.WriteFile(gate, []byte("go"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := <-reattachErr; err != nil {
		t.Fatalf("reattach: %v", err)
	}
	gotItems := items(t, a2, s)
	plans := 0
	for _, it := range gotItems {
		if _, ok := it.Kind.(*apppb.Item_Plan); ok {
			plans++
		}
	}
	if plans != 1 {
		t.Fatalf("plan items in transcript = %d, want 1 (summary=%q)", plans, summary(gotItems))
	}
	want := "user:plan-gate " + gate + " | agent:Before After | usage"
	if got := summary(gotItems); got != want {
		t.Fatalf("transcript = %q, want %q", got, want)
	}
}

func TestPluginLossBeforeFirstUpdatePreservesUserPromptOnReattach(t *testing.T) {
	for _, tc := range []struct {
		name             string
		dropFlushedWrite bool
	}{
		{name: "before user write", dropFlushedWrite: true},
		{name: "after user write before tag sync", dropFlushedWrite: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pluginDir := t.TempDir()
			holdsDir := shortTempDir(t)
			agentDir := t.TempDir()
			gate := filepath.Join(t.TempDir(), "go")
			opts := fakeacp.Options{Dir: agentDir}

			a1 := heldAgent(t, pluginDir, holdsDir, opts)
			out1 := &output{}
			s := app.SessionRef{ID: "v1", Cwd: t.TempDir()}
			errc := make(chan error, 1)
			go func() { errc <- a1.Turn(ctx(t), s, app.Prompt{Text: "before-gate " + gate}, out1) }()

			var p *proc
			var native string
			waitUntil(t, func() bool {
				a1.mu.Lock()
				defer a1.mu.Unlock()
				kt, ok := a1.held.active["v1"]
				if ok && kt.PromptID > 0 && kt.Native != "" && a1.proc != nil {
					p = a1.proc
					native = kt.Native
					return true
				}
				return false
			}, "session/prompt sent before first update")

			if _, err := os.Stat(a1.transcriptPath(native)); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("transcript should not exist before first update, err=%v", err)
			}

			// Detach the underlying holder connection directly so syncTag cannot
			// record UserWritten/StartOffset, modeling sudden plugin exit.
			p.p.Detach()
			if err := <-errc; !errors.Is(err, app.ErrDetached) {
				t.Fatalf("turn ended with %v, want ErrDetached", err)
			}
			if tc.dropFlushedWrite {
				_ = os.Remove(a1.transcriptPath(native))
			}
			s.Native = native

			// Let the held agent emit its reply and finish while no plugin is attached.
			if err := os.WriteFile(gate, []byte("go"), 0o600); err != nil {
				t.Fatal(err)
			}
			waitUntil(t, func() bool {
				b, err := os.ReadFile(filepath.Join(agentDir, "sessions.json"))
				return err == nil && strings.Contains(string(b), "After")
			}, "agent finishing while detached")

			a2 := heldAgent(t, pluginDir, holdsDir, opts)
			defer a2.Close()
			if err := a2.Reattach(ctx(t), s, &output{}); err != nil {
				t.Fatalf("reattach: %v", err)
			}
			want := "user:before-gate " + gate + " | agent:After | usage"
			if got := summary(items(t, a2, s)); got != want {
				t.Fatalf("transcript = %q, want %q", got, want)
			}
		})
	}
}

func TestZeroOutputErrorAfterDetachRemainsUnrecorded(t *testing.T) {
	pluginDir := t.TempDir()
	holdsDir := shortTempDir(t)
	agentDir := t.TempDir()
	gate := filepath.Join(t.TempDir(), "go")
	opts := fakeacp.Options{Dir: agentDir}

	a1 := heldAgent(t, pluginDir, holdsDir, opts)
	out1 := &output{}
	s := app.SessionRef{ID: "v1", Cwd: t.TempDir()}
	turnCtx, detach := context.WithCancelCause(ctx(t))
	errc := make(chan error, 1)
	go func() { errc <- a1.Turn(turnCtx, s, app.Prompt{Text: "fail-gate " + gate}, out1) }()

	var native string
	waitUntil(t, func() bool {
		a1.mu.Lock()
		defer a1.mu.Unlock()
		kt, ok := a1.held.active["v1"]
		if ok && kt.PromptID > 0 && kt.Native != "" {
			native = kt.Native
			return true
		}
		return false
	}, "session/prompt sent before zero-output failure")

	// Graceful detach while waiting for the agent response must not flush the
	// pending user prompt to the transcript prematurely.
	detach(app.ErrDetached)
	if err := <-errc; !errors.Is(err, app.ErrDetached) {
		t.Fatalf("first turn ended with %v, want ErrDetached", err)
	}
	a1.Detach()
	if _, err := os.Stat(a1.transcriptPath(native)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("transcript should remain absent after detach before agent output, err=%v", err)
	}
	s.Native = native

	// Reattach and release the gate so the agent fails with zero output.
	a2 := heldAgent(t, pluginDir, holdsDir, opts)
	defer a2.Close()
	reattachErr := make(chan error, 1)
	go func() { reattachErr <- a2.Reattach(ctx(t), s, &output{}) }()

	waitUntil(t, func() bool {
		a2.mu.Lock()
		defer a2.mu.Unlock()
		return a2.proc != nil
	}, "reattach to adopt holder")

	if err := os.WriteFile(gate, []byte("go"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := <-reattachErr; err == nil {
		t.Fatal("expected zero-output failure after reattach, got nil")
	}
	if _, err := os.Stat(a2.transcriptPath(native)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("transcript must remain unrecorded after zero-output failure across detach, err=%v", err)
	}
}

func heldAccountAgent(t *testing.T, pluginDir, holdsDir, holdKey, accountID string, o fakeacp.Options) *Agent {
	t.Helper()
	t.Setenv("GORACE", withFastRaceExit(os.Getenv("GORACE")))
	b, _ := json.Marshal(o)
	a, err := New(ctx(t), Config{
		Name:          "Fake",
		Lazy:          true,
		Command:       acp.Command{Path: os.Args[0], Env: fakeChildEnv(fakeEnv + "=" + string(b))},
		Dir:           pluginDir,
		TranscriptDir: pluginDir,
		HoldKey:       holdKey,
		AccountID:     accountID,
		AllowProvider: true,
		Version:       "1.2.3",
		Holds:         holdsDir,
		Holder:        []string{os.Args[0], "agent-hold"},
	})
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func TestHoldKeySeparatesAccountsAndRejectsMismatchedAccountTag(t *testing.T) {
	pluginDir := t.TempDir()
	holdsDir := shortTempDir(t)
	gate := filepath.Join(t.TempDir(), "go")
	opts := fakeacp.Options{Dir: t.TempDir()}

	defAgent := heldAccountAgent(t, pluginDir, holdsDir, "", "", opts)
	defer defAgent.Close()
	acctKey := pluginDir + "\x00acct-a"
	a1 := heldAccountAgent(t, pluginDir, holdsDir, acctKey, "acct-a", opts)

	defSock, err := defAgent.socket()
	if err != nil {
		t.Fatal(err)
	}
	acctSock, err := a1.socket()
	if err != nil {
		t.Fatal(err)
	}
	if defSock == acctSock {
		t.Fatalf("default and account shared socket %q", defSock)
	}

	out1 := &output{}
	s := app.SessionRef{
		ID:       "v1",
		Cwd:      t.TempDir(),
		Provider: &app.Provider{ID: "acct-a", Kind: apppb.ProviderKind_PROVIDER_KIND_AGENT_ACCOUNT},
	}
	turnCtx, detach := context.WithCancelCause(ctx(t))
	errc := make(chan error, 1)
	go func() { errc <- a1.Turn(turnCtx, s, app.Prompt{Text: "gate " + gate}, out1) }()

	waitUntil(t, func() bool {
		return strings.Contains(summary(liveOf(out1)), "agent:Before")
	}, "account turn streamed output")

	detach(app.ErrDetached)
	if err := <-errc; !errors.Is(err, app.ErrDetached) {
		t.Fatalf("detach: %v", err)
	}
	a1.Detach()
	s.Native = out1.bound

	// Another account ID pointed at the same socket must be refused without ending acct-a's holder.
	wrong := heldAccountAgent(t, pluginDir, holdsDir, acctKey, "acct-b", opts)
	defer wrong.Close()
	if err := wrong.Reattach(ctx(t), s, &output{}); err == nil || !strings.Contains(err.Error(), "acct-a") {
		t.Fatalf("mismatched account reattach = %v, want account mismatch error", err)
	}

	// The rightful account still adopts and finishes the held turn.
	a2 := heldAccountAgent(t, pluginDir, holdsDir, acctKey, "acct-a", opts)
	defer a2.Close()
	reattachErr := make(chan error, 1)
	go func() { reattachErr <- a2.Reattach(ctx(t), s, &output{}) }()
	waitUntil(t, func() bool {
		a2.mu.Lock()
		defer a2.mu.Unlock()
		return a2.proc != nil
	}, "rightful account to adopt holder")
	if err := os.WriteFile(gate, []byte("go"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := <-reattachErr; err != nil {
		t.Fatalf("rightful account reattach: %v", err)
	}
	if got := summary(items(t, a2, s)); !strings.Contains(got, "agent:Before After") {
		t.Fatalf("transcript = %q", got)
	}
}

func TestCompactionUpdateCannotOverwritePromptID(t *testing.T) {
	runSessionTakenOver(t, takeoverCase{
		model: "saved", effort: "high", models: []string{"saved", "other"}, compact: true,
	})
}

type pausedSubmission struct {
	*output
	ready, resume chan struct{}
	ctx           context.Context
}

func (o *pausedSubmission) Submitted() {
	close(o.ready)
	select {
	case <-o.resume:
	case <-o.ctx.Done():
	}
}

// Hold the compaction's config snapshot at the write boundary while the
// other session obtains its prompt ID. Neither turn needs to race a timer.
func saveDuringSubmission(t *testing.T, a *Agent, idle, long app.SessionRef, out *pausedSubmission) {
	t.Helper()
	p := a.cur.Load()
	opts := []acp.ConfigOption{{ID: "model", CurrentValue: []byte(`"saved"`), Options: acp.ConfigValues{{Value: "other"}}}}
	if !p.open.setConfig(idle.Native, opts, a.ModelOption) {
		t.Fatal("compacted session no longer pending validation")
	}
	a.writeTag(p, func(b []byte) error {
		var tag heldTag
		if err := json.Unmarshal(b, &tag); err != nil {
			t.Fatal(err)
		}
		if kt := tag.Turns[long.ID]; kt.Native != long.Native || kt.PromptID != 0 {
			t.Fatalf("expected a prepared turn without a prompt ID, got %+v", kt)
		}
		canOvertake := p.tagMu.TryLock()
		if canOvertake {
			p.tagMu.Unlock()
		}
		close(out.resume)
		waitUntil(t, func() bool {
			if !a.mu.TryLock() {
				return false
			}
			defer a.mu.Unlock()
			return a.held.active[long.ID].PromptID != 0
		}, "the prompt ID to be assigned during the holder write")
		if canOvertake {
			// Let an unprotected prompt write finish first, so the stale
			// snapshot deterministically overwrites its ID on regression.
			waitUntil(t, func() bool {
				return strings.Contains(summary(liveOf(out.output)), "agent:Before")
			}, "the prompt overtaking the stalled write")
		}
		if err := p.p.Held().SetTag(b); err != nil {
			t.Fatal(err)
		}
		return nil
	})
}

func TestSessionTakenOverConfirmsItsModel(t *testing.T) {
	models := []string{"saved", "other"}
	for _, tc := range []takeoverCase{
		// With no named choices, keep the saved model's effort.
		{name: "named_model", model: "saved", effort: "low", failAfterSnapshot: true,
			nextModel: "saved", wantEffort: "low"},
		// The snapshot still says saved, even though the agent already switched.
		{name: "default_model", models: models, model: "saved", effort: "high", failBeforeSnapshot: true,
			nextEffort: "high", wantEffort: "high"},
		// Confirming the model can echo the previous turn's explicit effort.
		{name: "default_effort", models: models, model: "saved", effort: "low",
			nextModel: "saved", wantEffort: "high"},
		{name: "no_model_option"},
	} {
		t.Run(tc.name, func(t *testing.T) { runSessionTakenOver(t, tc) })
	}
}

type takeoverCase struct {
	name                                  string
	models                                []string
	model, effort                         string
	compact                               bool
	failBeforeSnapshot, failAfterSnapshot bool
	nextModel, nextEffort                 string
	wantEffort                            string
}

func runSessionTakenOver(t *testing.T, tc takeoverCase) {
	pluginDir, holdsDir, agentDir := t.TempDir(), shortTempDir(t), t.TempDir()
	gate := filepath.Join(t.TempDir(), "go")
	var seedModels []string
	if tc.model != "" {
		seedModels = []string{tc.model}
	}
	seed := fake(t, fakeacp.Options{Dir: agentDir, Models: seedModels})
	seed.ModelOption, seed.EffortOption = "model", "thought_level"
	refs := make([]app.SessionRef, 2)
	for i, id := range []string{"v1", "v2"} {
		refs[i] = app.SessionRef{ID: id, Cwd: t.TempDir(), Model: tc.model, Effort: tc.effort}
		out := &output{}
		if err := seed.Turn(ctx(t), refs[i], app.Prompt{Text: "seed"}, out); err != nil {
			t.Fatal(err)
		}
		refs[i].Native = out.bound
		if len(tc.models) == 0 {
			refs[i].Effort = ""
		}
	}
	seed.Close()
	long, idle := refs[0], refs[1]

	start := func() *Agent {
		a := heldAgent(t, pluginDir, holdsDir, fakeacp.Options{
			Dir: agentDir, Models: tc.models, Modes: []string{"default"},
			OmitModelOnce: tc.failBeforeSnapshot || tc.failAfterSnapshot,
		})
		a.ModelOption, a.EffortOption, a.CheckResumedModel = "model", "thought_level", true
		kept := NewKeptModels(filepath.Join(pluginDir, "models.json"), a.ModelOption, a.EffortOption)
		a.Setup, a.Config, a.DefaultModel = kept.Keep, kept.KeepConfig, kept.DefaultModel
		a.DefaultEffort, a.KeepDefaultEffort = kept.DefaultEffort, kept.KeepDefaultEffort
		return a
	}
	a1 := start()
	if tc.compact {
		if err := a1.CompactWith(ctx(t), idle, &output{}, "/compact"); err != nil {
			t.Fatal(err)
		}
	} else if err := a1.Turn(ctx(t), idle, app.Prompt{Text: "one"}, &output{}); err != nil {
		t.Fatal(err)
	}
	failSwitch := func() {
		t.Helper()
		other := idle
		other.Model = "other"
		if err := a1.Turn(ctx(t), other, app.Prompt{Text: "refused"}, &output{}); err == nil || !strings.Contains(err.Error(), "did not confirm model") {
			t.Fatalf("want unconfirmed model switch, got %v", err)
		}
		if model, _, n := readFakeSession(t, agentDir, idle.Native); model != "other" || n != 2 {
			t.Fatalf("after unconfirmed switch: model=%q turns=%d, want other/2", model, n)
		}
	}
	if tc.failBeforeSnapshot {
		failSwitch()
	}
	// Starting the long turn writes a snapshot of both sessions.
	out1 := &output{}
	turnCtx, detach := context.WithCancelCause(ctx(t))
	var sink app.Output = out1
	if tc.compact {
		sink = &pausedSubmission{output: out1, ready: make(chan struct{}), resume: make(chan struct{}), ctx: turnCtx}
	}
	errc := make(chan error, 1)
	go func() { errc <- a1.Turn(turnCtx, long, app.Prompt{Text: "gate " + gate}, sink) }()
	if paused, ok := sink.(*pausedSubmission); ok {
		select {
		case <-paused.ready:
			saveDuringSubmission(t, a1, idle, long, paused)
		case err := <-errc:
			t.Fatalf("turn ended before submission: %v", err)
		case <-turnCtx.Done():
			t.Fatal(turnCtx.Err())
		}
	}
	waitUntil(t, func() bool {
		return strings.Contains(summary(liveOf(out1)), "agent:Before")
	}, "the long turn's output")
	if tc.failAfterSnapshot {
		failSwitch()
	}
	detach(app.ErrDetached)
	if err := <-errc; !errors.Is(err, app.ErrDetached) {
		t.Fatal(err)
	}
	a1.Detach()

	a2 := start()
	defer a2.Close()
	if err := os.WriteFile(gate, []byte("go"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := a2.Reattach(ctx(t), long, &output{}); err != nil {
		t.Fatal(err)
	}
	if tc.compact {
		if got := summary(items(t, a2, long)); !strings.Contains(got, "agent:Before After") {
			t.Fatalf("missing reply after takeover: %q", got)
		}
		if err := a2.Turn(ctx(t), idle, app.Prompt{Text: "two"}, &output{}); !errors.Is(err, app.ErrModelUnavailable) {
			t.Fatalf("expected the latest choices to exclude the compacted session's model, got %v", err)
		}
		return
	}
	idle.Model, idle.Effort = tc.nextModel, tc.nextEffort
	if err := a2.Turn(ctx(t), idle, app.Prompt{Text: "two"}, &output{}); err != nil {
		t.Fatal(err)
	}
	if idle.Model == "" && a2.DefaultModel() != tc.model {
		t.Errorf("learned default model = %q, want %q", a2.DefaultModel(), tc.model)
	}
	if got := summary(items(t, a2, idle)); !strings.Contains(got, "Heard: two [ "+tc.model+"]") {
		t.Errorf("reply = %q, want model %q", got, tc.model)
	}
	if model, effort, n := readFakeSession(t, agentDir, idle.Native); model != tc.model || effort != tc.wantEffort || n != 3 {
		t.Errorf("native model=%q effort=%q turns=%d, want %q/%q/3", model, effort, n, tc.model, tc.wantEffort)
	}
	if len(tc.models) > 0 && idle.Effort == "" {
		if got, ok := a2.DefaultEffort(tc.model); !ok || got != tc.wantEffort {
			t.Errorf("shared default effort = %q, known=%v, want %q", got, ok, tc.wantEffort)
		}
	}
	if tc.model == "" {
		if list, err := a2.History(ctx(t), 100); err != nil || len(list) != 2 {
			t.Errorf("without a model option: sessions=%d err=%v, want two sessions and no probe", len(list), err)
		}
	}
}

func TestCloseSessionWithDetachedHolderNoDeadlock(t *testing.T) {
	pluginDir := t.TempDir()
	holdsDir := shortTempDir(t)
	agentDir := t.TempDir()
	a := heldAgent(t, pluginDir, holdsDir, fakeacp.Options{Dir: agentDir})
	defer a.Close()

	s := app.SessionRef{ID: "v1", Cwd: t.TempDir()}
	out := &output{}
	if err := a.Turn(ctx(t), s, app.Prompt{Text: "hello"}, out); err != nil {
		t.Fatal(err)
	}
	if out.bound == "" {
		t.Fatal("session did not bind native id")
	}

	// CloseSession must syncTag after unlocking a.mu; previously deadlocked here
	// when a detached holder was active (p.p.Held() != nil).
	done := make(chan error, 1)
	go func() {
		done <- a.CloseSession(ctx(t), out.bound)
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("CloseSession: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("CloseSession deadlocked with detached holder")
	}
	// Runtime lock must remain usable after CloseSession.
	if a.Busy() {
		t.Fatal("agent reported busy after idle CloseSession")
	}
}

func TestCloseSessionWhileAnotherSessionStreamsOnSameHeldAccount(t *testing.T) {
	pluginDir := t.TempDir()
	holdsDir := shortTempDir(t)
	agentDir := t.TempDir()
	gate := filepath.Join(t.TempDir(), "go")
	a := heldAgent(t, pluginDir, holdsDir, fakeacp.Options{Dir: agentDir})
	defer a.Close()

	// Seed two sessions on the same resident held process.
	cwd := t.TempDir()
	s1 := app.SessionRef{ID: "stream-1", Cwd: cwd}
	out1 := &output{}
	if err := a.Turn(ctx(t), s1, app.Prompt{Text: "seed 1"}, out1); err != nil {
		t.Fatal(err)
	}
	s1.Native = out1.bound

	s2 := app.SessionRef{ID: "idle-2", Cwd: cwd}
	out2 := &output{}
	if err := a.Turn(ctx(t), s2, app.Prompt{Text: "seed 2"}, out2); err != nil {
		t.Fatal(err)
	}
	s2.Native = out2.bound

	// Start a streaming turn on s1 that waits for gate.
	liveOut := &output{}
	errc := make(chan error, 1)
	go func() {
		errc <- a.Turn(ctx(t), s1, app.Prompt{Text: "gate " + gate}, liveOut)
	}()
	waitUntil(t, func() bool {
		return strings.Contains(summary(liveOf(liveOut)), "agent:Before")
	}, "s1 streaming output")

	// Closing idle s2 on the same account must succeed WITHOUT disconnecting s1
	// and without stopping the shared process.
	if err := a.CloseSession(ctx(t), s2.Native); err != nil {
		t.Fatalf("CloseSession(s2) while s1 streaming: %v", err)
	}

	// Release s1 and confirm it finishes cleanly with full output.
	if err := os.WriteFile(gate, []byte("go"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := <-errc; err != nil {
		t.Fatalf("s1 streaming turn disrupted: %v", err)
	}
	if got := summary(items(t, a, s1)); !strings.Contains(got, "agent:Before After") {
		t.Fatalf("s1 missing output after s2 CloseSession: %q", got)
	}
}

func TestHoldSocketsLengthAndPrefixDisjoint(t *testing.T) {
	dir := "/tmp/h"
	for _, key := range []string{"", "default-dir", "plugin\x00acct-1", strings.Repeat("k", 120)} {
		mainSock, inspectSock := holdSockets(dir, key)
		if len(inspectSock) > len(mainSock) {
			t.Fatalf("key %q: inspectSock %q (%d) longer than mainSock %q (%d)", key, inspectSock, len(inspectSock), mainSock, len(mainSock))
		}
		if inspectSock == mainSock {
			t.Fatalf("key %q: inspectSock collides with mainSock %q", key, mainSock)
		}
		if !strings.HasPrefix(filepath.Base(inspectSock), "q") {
			t.Fatalf("key %q: inspectSock base %q missing q prefix", key, filepath.Base(inspectSock))
		}
	}
}

func TestCheckHeldSessionIdleNonDisruptiveAndFailClosed(t *testing.T) {
	pluginDir := t.TempDir()
	holdsDir := shortTempDir(t)
	agentDir := t.TempDir()
	gate := filepath.Join(t.TempDir(), "go")
	a1 := heldAgent(t, pluginDir, holdsDir, fakeacp.Options{Dir: agentDir})
	a1.cfg.Inspectable = true

	cwd := t.TempDir()
	s1 := app.SessionRef{ID: "held-1", Cwd: cwd}
	out1 := &output{}
	if err := a1.Turn(ctx(t), s1, app.Prompt{Text: "seed"}, out1); err != nil {
		t.Fatal(err)
	}
	s1.Native = out1.bound

	turnCtx, detach := context.WithCancelCause(ctx(t))
	liveOut := &output{}
	errc := make(chan error, 1)
	go func() { errc <- a1.Turn(turnCtx, s1, app.Prompt{Text: "gate " + gate}, liveOut) }()
	waitUntil(t, func() bool {
		return strings.Contains(summary(liveOf(liveOut)), "agent:Before")
	}, "s1 before detach")

	// While a1 is still attached, external CheckHeldSessionIdle must fail closed
	// WITHOUT disrupting a1's streaming connection.
	if err := CheckHeldSessionIdle(ctx(t), holdsDir, pluginDir, "", "unrelated-session"); err == nil {
		t.Fatal("CheckHeldSessionIdle allowed while another generation is attached")
	}

	// Detach a1: now holder is unattached with s1 actively running.
	detach(app.ErrDetached)
	if err := <-errc; !errors.Is(err, app.ErrDetached) {
		t.Fatalf("detach turn err = %v, want ErrDetached", err)
	}
	a1.Detach()

	waitUntil(t, func() bool {
		return CheckHeldSessionIdle(ctx(t), holdsDir, pluginDir, "", "unrelated-session") == nil
	}, "detached holder to show unattached")

	// s1 itself must be refused (running turn), while an unrelated session not
	// in tag.Open/tag.Turns is allowed.
	if err := CheckHeldSessionIdle(ctx(t), holdsDir, pluginDir, "", s1.Native); err == nil {
		t.Fatal("CheckHeldSessionIdle allowed active detached session")
	}

	// Clean up by reattaching and releasing gate.
	a2 := heldAgent(t, pluginDir, holdsDir, fakeacp.Options{Dir: agentDir})
	a2.cfg.Inspectable = true
	defer a2.Close()
	if err := os.WriteFile(gate, []byte("go"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := a2.Reattach(ctx(t), s1, &output{}); err != nil {
		t.Fatalf("reattach after CheckHeldSessionIdle: %v", err)
	}
}

func TestHeldTagActiveClassification(t *testing.T) {
	idleTag := []byte(`{"account":"acct-a","open":{"s1":{}}}`)
	if same, active := heldTagActive(idleTag, nil, false, "acct-a"); !same || active {
		t.Fatalf("idle tag = (%v, %v), want (true, false)", same, active)
	}
	if same, active := heldTagActive(idleTag, nil, false, "acct-b"); same || active {
		t.Fatalf("other account = (%v, %v), want (false, false)", same, active)
	}

	activeTag := []byte(`{"account":"acct-a","turns":{"t1":{"native":"s1","promptId":7}}}`)
	sentLog, err := json.Marshal(map[string]any{
		"id": 7, "method": "session/prompt", "params": acp.PromptRequest{SessionID: "s1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	sentLog = append(sentLog, '\n')
	if same, active := heldTagActive(activeTag, sentLog, false, "acct-a"); !same || !active {
		t.Fatalf("sent active turn = (%v, %v), want (true, true)", same, active)
	}
	if same, active := heldTagActive(activeTag, nil, false, "acct-a"); !same || active {
		t.Fatalf("unsent prompt with intact log = (%v, %v), want (true, false)", same, active)
	}
	if same, active := heldTagActive(activeTag, nil, true, "acct-a"); !same || !active {
		t.Fatalf("lost input log with turn tag = (%v, %v), want (true, true)", same, active)
	}
	// Startup-only tag (probe-only process before any turn) must identify the account as idle.
	startupTag, err := json.Marshal(heldTag{Account: "acct-a"})
	if err != nil {
		t.Fatal(err)
	}
	if same, active := heldTagActive(startupTag, nil, false, "acct-a"); !same || active {
		t.Fatalf("startup tag = (%v, %v), want (true, false)", same, active)
	}
	if same, active := heldTagActive(nil, nil, false, "acct-a"); same || active {
		t.Fatalf("empty tag = (%v, %v), want (false, false)", same, active)
	}

	// Missing socket must return nil; legacy main socket without inspect socket
	// must fail closed in both HasHeldTurn and RetireIdleHeld without Attach.
	holdsDir := t.TempDir()
	if err := RetireIdleHeld(ctx(t), holdsDir, "missing-key", "acct-a"); err != nil {
		t.Fatalf("RetireIdleHeld on missing socket = %v, want nil", err)
	}
	mainSock, _ := holdSockets(holdsDir, "legacy-key")
	if err := os.WriteFile(mainSock, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if !HasHeldTurn(ctx(t), holdsDir, "legacy-key", "acct-a") {
		t.Fatal("HasHeldTurn did not fail closed on legacy holder without inspect socket")
	}
	if err := RetireIdleHeld(ctx(t), holdsDir, "legacy-key", "acct-a"); err == nil {
		t.Fatal("RetireIdleHeld did not fail closed on legacy holder without inspect socket")
	}
}

// A turn asking for one left running also waits for an ending program.
func TestClaimingATurnWaitsForAnEndingProgram(t *testing.T) {
	a := fake(t, fakeacp.Options{Dir: t.TempDir()})
	stopped := make(chan struct{})
	a.mu.Lock()
	a.closing = stopped
	a.mu.Unlock()
	gone, cancel := context.WithCancel(ctx(t))
	cancel()
	if _, _, err := a.claimDetached(gone, app.SessionRef{ID: "v1"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("claimDetached while the last program ends = %v, want canceled", err)
	}
	a.mu.Lock()
	a.closing = nil
	a.mu.Unlock()
	close(stopped)
}

type errWriter struct{ err error }

func (w errWriter) Write([]byte) (int, error) { return 0, w.err }

func TestRecorderPendingUserWriteErrorSkipsCallback(t *testing.T) {
	rec := newRecorder(nil, errWriter{err: errors.New("disk full")}, nil)
	called := false
	rec.setPendingUser(line{Kind: "user", ID: "u1", Text: "hello"}, func() int64 { return 42 }, func(int64) {
		called = true
	})
	rec.flushPendingUser()
	if called {
		t.Fatal("onUserWritten must not fire when writing the pending user line fails")
	}
	if rec.err == nil {
		t.Fatal("expected recorder write error recorded")
	}
}
