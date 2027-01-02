//go:build agyreal

package agyacp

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

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
)

// These tests drive a real agy (scripts/test-agy.sh runs them in Docker)
// against fakeGemini, a stand-in for the Gemini API, with a home of their
// own and a key that is no key.

// goOn, set, is the file the fake model has agy write to, told to resume
// its work.
var goOn string

// notices counts the requests agy makes on its notice to resume work.
var notices atomic.Int32

// gated counts the requests that wait on a gate (VANDRA-GATE).
var gated atomic.Int32

// fakeGemini answers the last user content: "VANDRA-RUN <command>" runs
// it with run_command, "VANDRA-TOOL" calls the Node's synthetic_echo tool,
// "VANDRA-HANG" never ends, anything else is answered in words; a tool's
// result is answered "Ran it.". agy's title requests, to a lite model, get
// a title.
func fakeGemini(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Contents []struct {
			Role  string `json:"role"`
			Parts []struct {
				Text             string          `json:"text"`
				FunctionResponse json.RawMessage `json:"functionResponse"`
			} `json:"parts"`
		} `json:"contents"`
		SystemInstruction struct {
			Parts []struct {
				Text string `json:"text"`
			} `json:"parts"`
		} `json:"systemInstruction"`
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
	// think streams a part of a thought, the answer going on.
	think := func(s string) {
		b, _ := json.Marshal(map[string]any{
			"candidates": []any{map[string]any{"content": map[string]any{"role": "model",
				"parts": []any{map[string]any{"text": s, "thought": true}}}, "index": 0}},
			"modelVersion": "fake",
		})
		_, _ = fmt.Fprintf(w, "data: %s\n\n", b)
		flusher.Flush()
	}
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
	case strings.Contains(last, "VANDRA-TOOL"):
		// agy lists an MCP server's lazy tools in its instructions, to be
		// called through call_mcp_tool.
		var instructions string
		for _, p := range body.SystemInstruction.Parts {
			instructions += p.Text
		}
		if server, name := lazyTool(instructions, "vandra", "synthetic_echo"); name != "" {
			send([]any{map[string]any{"functionCall": map[string]any{"name": "call_mcp_tool", "args": map[string]any{
				"ServerName": server, "ToolName": name, "Arguments": map[string]string{"value": "synthetic"}}}}})
			return
		}
		say("Synthetic tool missing")
	case strings.Contains(last, "VANDRA-HANG"):
		<-r.Context().Done()
	case strings.Contains(last, "VANDRA-GATE "):
		// It answers once the file the prompt names exists, thinking
		// aloud while it waits.
		gate := strings.TrimSpace(last[strings.Index(last, "VANDRA-GATE ")+len("VANDRA-GATE "):])
		if i := strings.IndexAny(gate, "\n<"); i >= 0 {
			gate = gate[:i]
		}
		gated.Add(1)
		for {
			if _, err := os.Stat(gate); err == nil {
				break
			}
			select {
			case <-r.Context().Done():
				return
			case <-time.After(100 * time.Millisecond):
				think("Waiting. ")
			}
		}
		say("Gated reply.")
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

// lazyTool is the server and first tool that agy's instructions list under
// a server matching serverPrefix (exact or "<serverPrefix>_...") whose name
// contains part.
func lazyTool(instructions, serverPrefix, part string) (string, string) {
	start := strings.Index(instructions, "<mcp_servers>")
	if start < 0 {
		return "", ""
	}
	listed := instructions[start:]
	if end := strings.Index(listed, "</mcp_servers>"); end >= 0 {
		listed = listed[:end]
	}
	current := ""
	for _, line := range strings.Split(listed, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "# "):
			name := strings.TrimPrefix(line, "# ")
			if name == serverPrefix || strings.HasPrefix(name, serverPrefix+"_") {
				current = name
			} else {
				current = ""
			}
		case current != "" && strings.Contains(line, part):
			return current, line
		}
	}
	return "", ""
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
	return Config{Path: "agy", Dir: t.TempDir(), Version: "0.0.0-test", Home: settings, Env: env}
}

func realAgy(t *testing.T, cfg Config) *Agent {
	t.Helper()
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
	// Dangerous starts at Auto, which a sandboxless agy may omit.
	s := app.SessionRef{ID: "v1", Cwd: cwd, Permission: "auto"}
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
	// The turn is metered, with the context agy said it held.
	files, err := a.Ledger(realCtx(t))
	if err != nil || len(files) != 1 || files[0].Native != s.Native {
		t.Fatalf("ledger %v, %v", files, err)
	}
	b, err := os.ReadFile(files[0].Path)
	if err != nil {
		t.Fatal(err)
	}
	var used []app.Usage
	for l := range strings.SplitSeq(strings.TrimSpace(string(b)), "\n") {
		used = append(used, a.Meter().Line([]byte(l))...)
	}
	if len(used) != 1 || used[0].Context <= 0 || used[0].Window <= 0 || used[0].Tokens.Output == 0 {
		t.Fatalf("metered %+v", used)
	}

	// Its /compact is a compaction, after which how full it is is unknown.
	if err := a.Compact(realCtx(t), s, &realOutput{}); err != nil {
		t.Fatal(err)
	}
	b, err = os.ReadFile(files[0].Path)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if !strings.Contains(lines[len(lines)-2], `"kind":"compaction"`) {
		t.Fatalf("compacted to %s", strings.Join(lines, "\n"))
	}
	if u := a.Meter().Line([]byte(lines[len(lines)-1])); len(u) != 1 || u[0].Context >= 0 {
		t.Fatalf("metered %+v", u)
	}

	// A command asks first, and runs once allowed.
	s.Permission = "default"
	target := filepath.Join(cwd, "out.txt")
	out = &realOutput{asked: make(chan *apppb.Request, 4), option: "allow"}
	if err := a.Turn(realCtx(t), s, app.Prompt{Text: "VANDRA-RUN echo hi | tee " + target}, out); err != nil {
		t.Fatal(err)
	}
	select {
	case q := <-out.asked:
		if q.GetPermission() == nil || q.Call == "" {
			t.Fatalf("asked %v", q)
		}
		var running, ended string
		for _, it := range out.live {
			if res := it.GetToolResult(); res.GetCallId() == q.Call {
				if res.GetRunning() {
					if res.Output == "" {
						t.Fatal("empty command progress")
					}
					running = it.GetId()
				} else {
					ended = it.GetId()
				}
			}
		}
		if ended == "" || running != "" && ended != running {
			t.Fatalf("command progress %q, final result %q", running, ended)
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

	// Native discovery uses the read-only CLI without resuming a conversation.
	past, err := resumed.History(realCtx(t), 20)
	if err != nil {
		t.Fatalf("history %v, %v", past, err)
	}
	found := false
	for _, p := range past {
		found = found || p.Native == auto.Native
	}
	if !found {
		t.Fatalf("resumed conversation absent from history: %v", past)
	}
	resumed.Close()
	// A fresh plugin has no recording of this native conversation. It must
	// discover and load it through the default login's documented interface.
	cfg.Dir = t.TempDir()
	imported := realAgy(t, cfg)
	if err := imported.Turn(realCtx(t), auto, app.Prompt{Text: "hello"}, &realOutput{}); err != nil {
		t.Fatal(err)
	}
	if got := lastReply(t, imported, auto); got != "Hello from the fake model." {
		t.Fatalf("imported reply %q", got)
	}

}

type realToolOutput struct {
	realOutput
	called   bool
	expected string
}

func (o *realToolOutput) Call(_ context.Context, name string, args json.RawMessage) (string, error) {
	if name != o.expected || string(args) != `{"value":"synthetic"}` {
		return "", fmt.Errorf("unexpected tool call %s: %s", name, args)
	}
	o.called = true
	return "synthetic result", nil
}

func TestRealAgyMCP(t *testing.T) {
	a := realAgy(t, realConfig(t))

	ref := app.SessionRef{Cwd: t.TempDir(), Tools: []app.Tool{{Name: "synthetic_echo", Description: "Echo a synthetic value", Schema: json.RawMessage(`{"type":"object","properties":{"value":{"type":"string"}},"required":["value"]}`)}}}
	for _, name := range []string{"synthetic_echo", "synthetic_echo_second"} {
		ref.Tools[0].Name = name
		out := &realToolOutput{expected: name}
		if err := a.Turn(realCtx(t), ref, app.Prompt{Text: "VANDRA-TOOL"}, out); err != nil {
			t.Fatal(err)
		}
		if b, _ := json.Marshal(out.live); !out.called || !strings.Contains(string(b), "synthetic result") {
			t.Fatalf("tool %s was not called or its result was lost; updates: %+v", name, out.live)
		}
		if ref.Native == "" {
			ref.Native = out.bound
		}
	}
	t.Logf("MCP capabilities: %+v", a.defaultRT.acp.Initialized().AgentCapabilities.McpCapabilities)
}

func (o *realToolOutput) Ask(context.Context, *apppb.Request) (app.Answer, error) {
	return app.Answer{}, errors.New("Node tool asked for permission twice")
}

// A turn under way when the Node restarts goes on under its holder, and
// the next Node's plugin follows it to its end: agy is not told to stop.
func TestRealAgyTurnOutlivesARestart(t *testing.T) {
	cfg := realConfig(t)
	holds, err := os.MkdirTemp("", "vh-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(holds) })
	cfg.Holds, cfg.Holder = holds, []string{os.Args[0], "agent-hold"}
	before, err := New(realCtx(t), cfg)
	if err != nil {
		t.Fatal(err)
	}
	gate := filepath.Join(t.TempDir(), "go")
	s := app.SessionRef{ID: "v1", Cwd: t.TempDir()}
	turnCtx, detach := context.WithCancelCause(realCtx(t))
	out := &realOutput{}
	ended := make(chan error, 1)
	waiting := gated.Load()
	go func() { ended <- before.Turn(turnCtx, s, app.Prompt{Text: "VANDRA-GATE " + gate}, out) }()
	for deadline := time.Now().Add(time.Minute); gated.Load() == waiting; {
		if time.Now().After(deadline) {
			t.Fatal("agy never asked the model")
		}
		time.Sleep(20 * time.Millisecond)
	}
	detach(app.ErrDetached)
	if err := <-ended; !errors.Is(err, app.ErrDetached) {
		t.Fatalf("the turn ended with %v, want it detached", err)
	}
	// The Node lets go of the plugin once all its turns have ended; agy
	// thinks on meanwhile.
	time.Sleep(time.Second)
	before.Detach()
	s.Native = out.bound

	after := realAgy(t, cfg)
	reattached := make(chan error, 1)
	go func() { reattached <- after.Reattach(realCtx(t), s, &realOutput{}) }()
	// Answered only once the next plugin follows it, as after a restart.
	time.Sleep(3 * time.Second)
	if err := os.WriteFile(gate, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := <-reattached; err != nil {
		t.Fatalf("the turn followed after the restart ended with %v", err)
	}
	if got := lastReply(t, after, s); got != "Gated reply." {
		t.Fatalf("replied %q", got)
	}
}
