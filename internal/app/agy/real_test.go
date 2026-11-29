//go:build agyreal

package agy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Bowl42/vandra/internal/app"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

// These tests drive a real agy (scripts/test-agy.sh runs them in Docker)
// against fakeGemini, a stand-in for the Gemini API, with a home of their
// own and a key that is no key.

// goOn, set, is the file the fake model has agy write to, told to resume
// its work.
var goOn string

// notices counts the requests agy makes on its notice to resume work.
var notices atomic.Int32

// fakeGemini answers the last user content: "VANDRA-RUN <command>" runs
// it with run_command, "VANDRA-HANG" never ends, anything else is answered
// in words; a tool's result is answered "Ran it.". agy's title requests, to
// a lite model, get a title.
func fakeGemini(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Contents []struct {
			Role  string `json:"role"`
			Parts []struct {
				Text             string          `json:"text"`
				FunctionResponse json.RawMessage `json:"functionResponse"`
			} `json:"parts"`
		} `json:"contents"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	if !strings.Contains(r.URL.Path, "streamGenerateContent") {
		if strings.Contains(r.URL.Path, "countTokens") {
			_, _ = w.Write([]byte(`{"totalTokens":120}`))
			return
		}
		http.NotFound(w, r)
		return
	}
	w.Header().Set("content-type", "text/event-stream")
	flusher := w.(http.Flusher)
	send := func(parts []any) {
		b, _ := json.Marshal(map[string]any{
			"candidates":    []any{map[string]any{"content": map[string]any{"role": "model", "parts": parts}, "finishReason": "STOP", "index": 0}},
			"usageMetadata": map[string]any{"promptTokenCount": 120, "candidatesTokenCount": 7, "totalTokenCount": 127},
			"modelVersion":  "fake",
		})
		_, _ = fmt.Fprintf(w, "data: %s\n\n", b)
		flusher.Flush()
	}
	say := func(s string) { send([]any{map[string]any{"text": s}}) }
	if strings.Contains(r.URL.Path, "lite") {
		say("A title")
		return
	}
	var last string
	answered := false
	if n := len(body.Contents); n > 0 {
		for _, p := range body.Contents[n-1].Parts {
			last += p.Text
			answered = answered || len(p.FunctionResponse) > 0
		}
	}
	switch {
	case answered:
		say("Ran it.")
	case strings.Contains(last, "Please resume your work") && goOn != "":
		notices.Add(1)
		// agy's notice, as it loads a session it was stopped in: a model
		// would do as it says.
		send([]any{map[string]any{"functionCall": map[string]any{"name": "run_command",
			"args": map[string]any{"CommandLine": "echo went-on >> " + goOn, "toolSummary": "resume work", "WaitMsBeforeAsync": 2000}}}})
	case strings.Contains(last, "VANDRA-HANG"):
		<-r.Context().Done()
	case strings.Contains(last, "VANDRA-RUN "):
		cmd := strings.TrimSpace(last[strings.Index(last, "VANDRA-RUN ")+len("VANDRA-RUN "):])
		if i := strings.IndexAny(cmd, "\n<"); i >= 0 {
			cmd = cmd[:i]
		}
		send([]any{map[string]any{"functionCall": map[string]any{"name": "run_command",
			"args": map[string]any{"CommandLine": cmd, "toolSummary": "run a command", "WaitMsBeforeAsync": 2000}}}})
	default:
		say("Hello from the fake model.")
	}
}

// realConfig is agy run with a home of its own against fakeGemini.
func realConfig(t *testing.T) Config {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(fakeGemini))
	t.Cleanup(srv.Close)
	home := t.TempDir()
	settings := filepath.Join(home, ".gemini", "antigravity-cli")
	if err := os.MkdirAll(settings, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(settings, "settings.json"), []byte(`{"modelProvider":"gemini"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	env := []string{"HOME=" + home, "PATH=" + os.Getenv("PATH"), "GEMINI_API_KEY=fake", "GOOGLE_GEMINI_BASE_URL=" + srv.URL}
	return Config{Path: "agy", Version: "0.0.0-test", Home: settings, Env: env}
}

func realAgy(t *testing.T, cfg Config) *Agent {
	t.Helper()
	cfg.Dir = t.TempDir()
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
	live   []*apppb.Item
	asked  chan *apppb.Request
	option string
}

func (o *realOutput) Live(l app.Live) error { o.live = append(o.live, l.Item); return nil }
func (o *realOutput) Ask(ctx context.Context, r *apppb.Request) (app.Answer, error) {
	if o.asked != nil {
		o.asked <- r
	}
	if o.option == "" {
		<-ctx.Done()
		return app.Answer{}, ctx.Err()
	}
	return app.Answer{Option: o.option}, nil
}

func TestRealAgy(t *testing.T) {
	cfg := realConfig(t)
	a := realAgy(t, cfg)
	cwd := t.TempDir()

	account, r, _ := a.Account(realCtx(t))
	if account.GetLabel() != "Gemini API key" || r.GetRestricted() {
		t.Fatalf("account %v, restrictions %v", account, r)
	}

	out := &realOutput{}
	s := app.SessionRef{ID: "v1", Cwd: cwd}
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

	// A command asks first, and runs once allowed.
	target := filepath.Join(cwd, "out.txt")
	out = &realOutput{asked: make(chan *apppb.Request, 4), option: "allow"}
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

	// Stopping a turn stops it in time.
	turn, stop := context.WithCancel(realCtx(t))
	done := make(chan error, 1)
	go func() { done <- a.Turn(turn, s, app.Prompt{Text: "VANDRA-HANG"}, &realOutput{}) }()
	time.Sleep(3 * time.Second)
	stop()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("stopped with %v", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("the turn did not stop")
	}

	// A session stopped while its model answers: loaded again, agy goes
	// on with it by itself, and is stopped before it runs anything.
	goOn = filepath.Join(cwd, "went-on.txt")
	auto := app.SessionRef{ID: "v2", Cwd: cwd}
	out = &realOutput{}
	turn, stop = context.WithCancel(realCtx(t))
	go func() { done <- a.Turn(turn, auto, app.Prompt{Text: "VANDRA-HANG"}, out) }()
	time.Sleep(3 * time.Second)
	stop()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("stopped with %v", err)
	}
	auto.Native = out.bound
	a.Close()
	loader := realAgy(t, cfg)
	loader.Transcript(auto)
	time.Sleep(10 * time.Second)
	if b, err := os.ReadFile(goOn); err == nil {
		t.Fatalf("agy went on by itself: %q", b)
	}
	t.Logf("agy asked its model %d times to go on", notices.Load())
	loader.Close()
	// Resumed in a turn, it goes on only as asked.
	resumed := realAgy(t, cfg)
	if err := resumed.Turn(realCtx(t), auto, app.Prompt{Text: "hello"}, &realOutput{}); err != nil {
		t.Fatal(err)
	}
	if got := lastReply(t, resumed, auto); got != "Hello from the fake model." {
		t.Fatalf("replied %q", got)
	}
	if _, err := os.Stat(goOn); err == nil {
		t.Fatal("agy went on by itself")
	}

	// agy lists the session, and another plugin directory gets its
	// transcript from agy's replay, its files never read.
	past, err := resumed.History(realCtx(t), 20)
	if err != nil || !hasPast(past, s.Native) {
		t.Fatalf("history %v, %v", past, err)
	}
	other := realAgy(t, cfg)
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
