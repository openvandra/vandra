//go:build ompreal

package omp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/acp"
	"github.com/openvandra/vandra/internal/apppb"
)

// These tests drive a real omp acp (scripts/test-omp.sh runs them in Docker)
// against fakeModel, a stand-in for an OpenAI-compatible endpoint, with a
// throwaway home.

type fakeModelServer struct {
	mu     sync.Mutex
	models []string
}

func (f *fakeModelServer) sawModel(id string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Contains(f.models, id)
}

func (f *fakeModelServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Model    string `json:"model"`
		Messages []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	if body.Model != "" {
		f.mu.Lock()
		f.models = append(f.models, body.Model)
		f.mu.Unlock()
	}
	text := func(c json.RawMessage) string {
		var s string
		if json.Unmarshal(c, &s) == nil {
			return s
		}
		var parts []struct {
			Text string `json:"text"`
		}
		_ = json.Unmarshal(c, &parts)
		var out []string
		for _, p := range parts {
			out = append(out, p.Text)
		}
		return strings.Join(out, "")
	}
	w.Header().Set("content-type", "text/event-stream")
	flusher := w.(http.Flusher)
	send := func(delta map[string]any, finish any) {
		chunk := map[string]any{
			"id": "c", "object": "chat.completion.chunk", "created": 1, "model": body.Model,
			"choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": finish}},
		}
		if finish != nil {
			chunk["usage"] = map[string]any{"prompt_tokens": 20, "completion_tokens": 3, "total_tokens": 23}
		}
		b, _ := json.Marshal(chunk)
		_, _ = fmt.Fprintf(w, "data: %s\n\n", b)
		flusher.Flush()
	}
	say := func(s string) {
		send(map[string]any{"role": "assistant", "content": s}, nil)
		send(map[string]any{}, "stop")
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
		flusher.Flush()
	}
	if len(body.Messages) == 0 {
		say("Hello from the fake model.")
		return
	}
	last := body.Messages[len(body.Messages)-1]
	if last.Role != "user" {
		say("Ran it.")
		return
	}
	prompt := text(last.Content)
	switch {
	case strings.Contains(prompt, "VANDRA-HANG"):
		send(map[string]any{"role": "assistant", "content": "Working"}, nil)
		<-r.Context().Done()
	case strings.Contains(prompt, "VANDRA-WRITE "):
		rest := strings.TrimSpace(prompt[strings.Index(prompt, "VANDRA-WRITE ")+len("VANDRA-WRITE "):])
		if i := strings.IndexAny(rest, "\n<"); i >= 0 {
			rest = rest[:i]
		}
		path, content, _ := strings.Cut(rest, " ")
		args, _ := json.Marshal(map[string]any{"path": path, "content": content})
		send(map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{
			"index": 0, "id": fmt.Sprintf("call_%d", time.Now().UnixNano()),
			"type": "function", "function": map[string]any{"name": "write", "arguments": string(args)},
		}}}, nil)
		send(map[string]any{}, "tool_calls")
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
		flusher.Flush()
	case strings.Contains(prompt, "VANDRA-RUN "):
		cmd := strings.TrimSpace(prompt[strings.Index(prompt, "VANDRA-RUN ")+len("VANDRA-RUN "):])
		if i := strings.IndexAny(cmd, "\n<"); i >= 0 {
			cmd = cmd[:i]
		}
		args, _ := json.Marshal(map[string]any{"command": cmd})
		send(map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{
			"index": 0, "id": fmt.Sprintf("call_%d", time.Now().UnixNano()),
			"type": "function", "function": map[string]any{"name": "bash", "arguments": string(args)},
		}}}, nil)
		send(map[string]any{}, "tool_calls")
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
		flusher.Flush()
	default:
		say("Hello from the fake model.")
	}
}

func realConfig(t *testing.T) (Config, *fakeModelServer) {
	t.Helper()
	fake := &fakeModelServer{}
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)
	home := t.TempDir()
	agentDir := filepath.Join(home, ".omp", "agent")
	if err := os.MkdirAll(agentDir, 0o700); err != nil {
		t.Fatal(err)
	}
	models := fmt.Sprintf(
		`{"providers":{"fake":{"baseUrl":%q,"api":"openai-completions","apiKey":"none","models":[{"id":"fake-1","name":"Fake One","reasoning":true},{"id":"fake-2","name":"Fake Two","reasoning":true}]}}}`,
		srv.URL+"/v1",
	)
	if err := os.WriteFile(filepath.Join(agentDir, "models.json"), []byte(models), 0o600); err != nil {
		t.Fatal(err)
	}
	env := []string{"HOME=" + home, "PATH=" + os.Getenv("PATH")}
	return Config{Path: "omp", Version: "0.0.0-test", Env: env}, fake
}

func realOmp(t *testing.T, cfg Config) *Agent {
	t.Helper()
	if cfg.Dir == "" {
		cfg.Dir = t.TempDir()
	}
	a, err := New(realCtx(t), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	return a
}

func realCtx(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	t.Cleanup(cancel)
	return ctx
}

type realOutput struct {
	output
	asked chan *apppb.Request
	allow bool
}

func (o *realOutput) Ask(ctx context.Context, r *apppb.Request) (app.Answer, error) {
	if o.asked != nil {
		o.asked <- r
	}
	if !o.allow {
		<-ctx.Done()
		return app.Answer{}, ctx.Err()
	}
	for _, opt := range r.GetPermission().GetOptions() {
		if opt.GetKind() == apppb.OptionKind_OPTION_KIND_ALLOW_ONCE {
			return app.Answer{Option: opt.GetId()}, nil
		}
	}
	return app.Answer{}, nil
}

func TestRealOmpRejectedSelection(t *testing.T) {
	cfg, fake := realConfig(t)
	a := realOmp(t, cfg)
	out := &realOutput{}
	s := app.SessionRef{ID: "v1", Cwd: t.TempDir(), Model: "fake/retired"}
	prompt := app.Prompt{Text: "hello"}
	rejected := func(selection string) {
		t.Helper()
		err := a.Turn(realCtx(t), s, prompt, out)
		var rpc *acp.RPCError
		if !errors.As(err, &rpc) || !strings.Contains(err.Error(), selection) {
			t.Fatalf("expected rejection of %s, got %v", selection, err)
		}
		if fake.sawModel("fake-1") || fake.sawModel("fake-2") {
			t.Fatal("sent the prompt despite a rejected selection")
		}
	}
	rejected(`model "fake/retired"`)
	s.Native = out.bound
	s.Model = "fake/fake-2"
	s.Effort = "unknown"
	rejected(`effort "unknown"`)
	s.Effort = "low"
	if err := a.Turn(realCtx(t), s, prompt, out); err != nil {
		t.Fatal(err)
	}
	if !fake.sawModel("fake-2") {
		t.Fatal("correcting the selection did not reach the chosen model")
	}
}

func TestRealOmp(t *testing.T) {
	cfg, fake := realConfig(t)
	pluginDir := t.TempDir()
	cfg.Dir = pluginDir
	a := realOmp(t, cfg)
	cwd := t.TempDir()

	// Basic turn with model and effort chosen by category ("thought_level" -> "thinking").
	out := &realOutput{}
	s := app.SessionRef{ID: "v1", Cwd: cwd, Permission: "default", Model: "fake/fake-2", Effort: "low"}
	if err := a.Turn(realCtx(t), s, app.Prompt{Text: "hello"}, out); err != nil {
		t.Fatal(err)
	}
	if out.bound == "" || !out.applied {
		t.Fatalf("bound %q, applied %v", out.bound, out.applied)
	}
	s.Native = out.bound
	if got := lastReply(t, a, s); got != "Hello from the fake model." {
		t.Fatalf("replied %q", got)
	}
	if !fake.sawModel("fake-2") {
		t.Fatalf("fake model never saw fake-2: %v", fake.models)
	}

	// Models and thinking levels are kept and restored across restarts.
	models, err := a.Models(realCtx(t))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(models, func(m *apppb.Model) bool { return m.GetId() == "fake/fake-2" && len(m.GetEfforts()) > 0 }) {
		t.Fatalf("models %v", models)
	}

	// In default mode, a command asks permission first and runs once allowed.
	target := filepath.Join(cwd, "out.txt")
	out = &realOutput{asked: make(chan *apppb.Request, 4), allow: true}
	if err := a.Turn(realCtx(t), s, app.Prompt{Text: "VANDRA-RUN echo hi > " + target}, out); err != nil {
		t.Fatal(err)
	}
	select {
	case q := <-out.asked:
		if q.GetPermission() == nil || q.Call == "" {
			t.Fatalf("asked %v", q)
		}
	default:
		t.Fatal("not asked")
	}
	if b, err := os.ReadFile(target); err != nil || strings.TrimSpace(string(b)) != "hi" {
		t.Fatalf("ran %q, %v", b, err)
	}
	if got := lastReply(t, a, s); got != "Ran it." {
		t.Fatalf("replied %q", got)
	}

	// In default mode, a plain file edit runs without an ACP permission
	// request, one reason omp's level is declared full.
	edited := filepath.Join(cwd, "note.txt")
	out = &realOutput{asked: make(chan *apppb.Request, 4)}
	if err := a.Turn(realCtx(t), s, app.Prompt{Text: "VANDRA-WRITE " + edited + " edited"}, out); err != nil {
		t.Fatal(err)
	}
	select {
	case q := <-out.asked:
		t.Fatalf("unexpected permission request for plain file edit: %v", q)
	default:
	}
	if b, err := os.ReadFile(edited); err != nil || strings.TrimSpace(string(b)) != "edited" {
		t.Fatalf("edited %q, %v", b, err)
	}
	if got := lastReply(t, a, s); got != "Ran it." {
		t.Fatalf("replied %q", got)
	}

	// Stopping a turn stops it in time.
	turn, stop := context.WithCancel(realCtx(t))
	done := make(chan error, 1)
	go func() { done <- a.Turn(turn, s, app.Prompt{Text: "VANDRA-HANG"}, &realOutput{}) }()
	time.Sleep(2 * time.Second)
	stop()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("stopped with %v", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("the turn did not stop")
	}

	// History lists the session, and another plugin directory gets its
	// transcript from omp's replay.
	past, err := a.History(realCtx(t), 20)
	if err != nil || !hasPast(past, s.Native) {
		t.Fatalf("history %v, %v", past, err)
	}
	otherCfg := cfg
	otherCfg.Dir = ""
	other := realOmp(t, otherCfg)
	path := other.Transcript(s).Path
	deadline := time.Now().Add(30 * time.Second)
	for {
		if b, err := os.ReadFile(path); err == nil && strings.Contains(string(b), "Hello from the fake model.") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no transcript from the replay")
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func hasPast(past []app.Past, native string) bool {
	for _, p := range past {
		if p.Native == native {
			return true
		}
	}
	return false
}
