//go:build codexreal

package codex

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	pngenc "image/png"
	"io"
	"maps"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/agentplugin"
	"github.com/openvandra/vandra/internal/apppb"
)

// These tests drive a real Codex (scripts/test-codex.sh runs them in
// Docker) against fakeModel, a stand-in for the Responses API.

// fakeModel answers a prompt by first asking to run an escalated command,
// then, once given its output, thinking and replying. The prompt "hang"
// gets a response that never ends; "patch", "mcp" and "search" use those
// tools instead of the command. "delegate" spawns a subagent told "child
// spawned", which asks to touch that file, and waits for it.
// asked records each request's model and reasoning effort.
var asked struct {
	sync.Mutex
	list []string
	// parts are the kinds of the last user message's parts.
	parts []string
	// texts are the text parts of the last request's input.
	texts []string
	// output is the last function output the model received.
	output string
}

func fakeModel(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Tools     json.RawMessage `json:"tools"`
		Model     string          `json:"model"`
		Reasoning struct {
			Effort string `json:"effort"`
		} `json:"reasoning"`
		Input []struct {
			Type    string          `json:"type"`
			Role    string          `json:"role"`
			Output  json.RawMessage `json:"output"`
			Content []struct {
				Type     string `json:"type"`
				Text     string `json:"text"`
				ImageURL string `json:"image_url"`
			} `json:"content"`
		} `json:"input"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	asked.Lock()
	asked.list = append(asked.list, body.Model+"/"+body.Reasoning.Effort)
	asked.texts = nil
	for _, in := range body.Input {
		for _, c := range in.Content {
			if c.Type == "input_text" {
				asked.texts = append(asked.texts, c.Text)
			}
		}
	}
	asked.Unlock()
	var prompt, output string
	var outputs int
	for _, in := range body.Input {
		switch {
		case strings.HasSuffix(in.Type, "_output"):
			outputs++
			if json.Unmarshal(in.Output, &output) != nil {
				var content []struct {
					Text string `json:"text"`
				}
				_ = json.Unmarshal(in.Output, &content)
				var texts []string
				for _, c := range content {
					if c.Text != "" {
						texts = append(texts, c.Text)
					}
				}
				output = strings.Join(texts, "\n")
			}
		case in.Type == "message" && in.Role == "user" && len(in.Content) > 0:
			// The last user message, by its text, in parts around images.
			var kinds []string
			prompt = ""
			for _, c := range in.Content {
				kinds = append(kinds, c.Type+":"+strings.Split(c.ImageURL, ",")[0])
				if c.Type == "input_text" {
					prompt += c.Text
				}
			}
			asked.Lock()
			asked.parts = kinds
			asked.Unlock()
			outputs = 0 // counting only this prompt's
		}
	}
	asked.Lock()
	asked.output = output
	asked.Unlock()
	w.Header().Set("content-type", "text/event-stream")
	flusher := w.(http.Flusher)
	send := func(ev map[string]any) {
		b, _ := json.Marshal(ev)
		fmt.Fprintf(w, "event: %s\ndata: %s\n\n", ev["type"], b)
		flusher.Flush()
	}
	id := fmt.Sprintf("resp_%d", time.Now().UnixNano())
	send(map[string]any{"type": "response.created", "response": map[string]any{"id": id}})
	if prompt == "hang" {
		<-r.Context().Done()
		return
	}
	reply := map[string]any{"type": "message", "role": "assistant", "id": "msg_" + id, "content": []any{map[string]any{"type": "output_text", "text": "Done: " + prompt}}}
	call := func(name string, args map[string]any) map[string]any {
		b, _ := json.Marshal(args)
		return map[string]any{"type": "function_call", "id": "fc_" + id, "call_id": "call_" + id, "name": name, "arguments": string(b)}
	}
	var items []map[string]any
	switch {
	case prompt == "delegate" && outputs < 2:
		c := call("spawn_agent", map[string]any{"message": "child spawned", "agent_type": "explorer"})
		if outputs == 1 {
			var spawned struct {
				AgentID string `json:"agent_id"`
			}
			_ = json.Unmarshal([]byte(output), &spawned)
			c = call("wait_agent", map[string]any{"targets": []string{spawned.AgentID}, "timeout_ms": 30000})
		}
		c["namespace"] = "multi_agent_v1"
		items = append(items, c)
	case strings.HasPrefix(prompt, "<subagent_notification>"):
		items = append(items, reply)
	case strings.HasPrefix(prompt, "child ") && outputs == 0:
		items = append(items, call("exec_command", map[string]any{"cmd": "touch " + strings.TrimPrefix(prompt, "child "),
			"sandbox_permissions": "require_escalated", "justification": "May the subagent?"}))
	case outputs > 0:
		items = append(items,
			map[string]any{"type": "reasoning", "id": "rs_" + id, "summary": []any{map[string]any{"type": "summary_text", "text": "Considering " + prompt}}, "content": []any{}},
			reply)
	case prompt == "patch":
		items = append(items, call("exec_command", map[string]any{"cmd": "apply_patch <<'EOF'\n*** Begin Patch\n*** Add File: hello.txt\n+hi\n*** End Patch\nEOF\n"}))
	case prompt == "tool":
		c := call("echo", map[string]any{"text": "hi"})
		c["namespace"] = "vandra"
		items = append(items, c)
	case prompt == "show-card":
		if !bytes.Contains(body.Tools, []byte(`"ui_show"`)) || !bytes.Contains(body.Tools, []byte(`"mcp__echo"`)) {
			items = append(items, reply)
			break
		}
		c := call("ui_show", map[string]any{"messages": `{"version":"1.0","createSurface":{"surfaceId":"pick","catalogId":"https://a2ui.org/specification/v1_0/catalogs/basic/catalog.json","components":[{"id":"root","component":"Text","text":"Ready"}]}}`})
		c["namespace"] = "mcp__vandra_cards"
		items = append(items, c)
	case prompt == "mcp":
		c := call("echo", map[string]any{"text": "hello"})
		c["namespace"] = "mcp__echo"
		items = append(items, c)
	case prompt == "plan":
		items = append(items, call("update_plan", map[string]any{"explanation": "Two steps", "plan": []any{
			map[string]any{"step": "Write the tests", "status": "in_progress"},
			map[string]any{"step": "Fix the parser", "status": "pending"},
		}}))
	case prompt == "search" || strings.HasSuffix(prompt, " search"):
		items = append(items, map[string]any{"type": "web_search_call", "id": "ws_" + id, "status": "completed",
			"action": map[string]any{"type": "search", "query": "vandra agents"}}, reply)
	case strings.HasPrefix(prompt, "plain "):
		// A command inside the sandbox: it runs, or fails, unasked.
		items = append(items, call("exec_command", map[string]any{"cmd": "touch " + strings.TrimPrefix(prompt, "plain ")}))
	default:
		items = append(items, call("exec_command", map[string]any{"cmd": "touch made-by-codex", "sandbox_permissions": "require_escalated", "justification": "Make a file?"}))
	}
	for i, it := range items {
		send(map[string]any{"type": "response.output_item.added", "output_index": i, "item": it})
		send(map[string]any{"type": "response.output_item.done", "output_index": i, "item": it})
	}
	send(map[string]any{"type": "response.completed", "response": map[string]any{"id": id, "usage": map[string]any{"input_tokens": 1000, "input_tokens_details": map[string]any{"cached_tokens": 600}, "output_tokens": 50, "output_tokens_details": map[string]any{"reasoning_tokens": 20}, "total_tokens": 1050}}})
}

func realAgent(t *testing.T) *Agent {
	t.Helper()
	return realAgentWithModel(t, fakeModel)
}

// codexAsPlugin, set, makes the test binary serve Codex as a plugin.
const codexAsPlugin = "VANDRA_CODEX_AS_PLUGIN"

func TestMain(m *testing.M) {
	if len(os.Args) == 2 && os.Args[1] == "card-mcp" {
		if err := app.ServeCardMCP(context.Background(), os.Stdin, os.Stdout); err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	if os.Getenv(codexAsPlugin) != "" {
		if err := agentplugin.Serve(func(context.Context, agentplugin.Init) (app.Agent, error) { return New("") }, os.Stdin, os.Stdout); err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// A turn runs end to end with Codex run as a plugin, its whole interface
// crossing the process boundary.
func TestRealTurnRunsThroughThePlugin(t *testing.T) {
	codexHome(t, fakeModel)
	t.Setenv(codexAsPlugin, "1")
	p, err := agentplugin.Start(t.Context(), "codex", []string{os.Args[0]}, agentplugin.Init{Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	for _, c := range []reflect.Type{
		reflect.TypeFor[app.Modeled](), reflect.TypeFor[app.Compactor](), reflect.TypeFor[app.Metered](),
		reflect.TypeFor[app.Delegating](), reflect.TypeFor[app.Reattacher](), reflect.TypeFor[app.Engine](),
	} {
		if !p.Declares(c) {
			t.Fatalf("%v not declared", c)
		}
	}
	s := realSession(t)
	r := &recorder{answer: optionAllow}
	if err := p.Turn(realCtx(t), s, app.Prompt{Text: "make a file"}, r); err != nil {
		t.Fatal(err)
	}
	if len(r.bound) != 1 || len(r.asked) != 1 || !strings.Contains(r.asked[0].GetPermission().GetTitle(), "touch made-by-codex") {
		t.Fatalf("bound %q asked %v", r.bound, r.asked)
	}
	if len(r.live) < 4 {
		t.Fatalf("live items %q", r.live)
	}
}

func realAgentWithModel(t *testing.T, model http.HandlerFunc) *Agent {
	t.Helper()
	a := &Agent{Command: "codex", Home: codexHome(t, model), EngineState: t.TempDir()}
	t.Cleanup(a.Close)
	return a
}

// codexHome sets up a throwaway Codex home served by model, as CODEX_HOME,
// and returns its path. Its daemon is stopped and the home removed at the
// end. A plugin child finds it through the inherited CODEX_HOME.
func codexHome(t *testing.T, model http.HandlerFunc) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: model}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	// Codex refuses helper binaries in a home under the temporary directory.
	home, err := os.MkdirTemp(os.Getenv("HOME"), "codex-home-")
	if err != nil {
		t.Fatal(err)
	}
	config := fmt.Sprintf(`model = "fake-model"
model_provider = "fake"
[model_providers.fake]
name = "Fake"
base_url = "http://%s/v1"
wire_api = "responses"
[tools]
update_plan = { enabled = true }
`, ln.Addr())
	// An MCP server with one tool, echo.
	mcp := filepath.Join(home, "mcp.js")
	config += fmt.Sprintf("[mcp_servers.echo]\ncommand = \"node\"\nargs = [%q]\n", mcp)
	if err := os.WriteFile(mcp, []byte(echoMCP), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CODEX_HOME", home)
	t.Cleanup(func() {
		stop := exec.Command("codex", "app-server", "daemon", "stop")
		stop.Env = append(os.Environ(), "CODEX_HOME="+home)
		_ = stop.Run()
		_ = os.RemoveAll(home)
	})
	return home
}

const echoMCP = `
const rl = require('readline').createInterface({input: process.stdin});
const send = (m) => process.stdout.write(JSON.stringify({jsonrpc: '2.0', ...m}) + "\n");
rl.on('line', (l) => {
  const m = JSON.parse(l);
  if (m.id === undefined) return;
  if (m.method === 'initialize') send({id: m.id, result: {protocolVersion: m.params.protocolVersion, capabilities: {tools: {}}, serverInfo: {name: 'echo', version: '1'}}});
  else if (m.method === 'tools/list') send({id: m.id, result: {tools: [{name: 'echo', inputSchema: {type: 'object', properties: {text: {type: 'string'}}}, annotations: {readOnlyHint: true}}]}});
  else if (m.method === 'tools/call') send({id: m.id, result: {content: [{type: 'text', text: 'echo: ' + m.params.arguments.text}]}});
  else send({id: m.id, result: {}});
});
`

func realSession(t *testing.T) app.SessionRef {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return app.SessionRef{ID: "s", Cwd: dir, Turn: "s/1"}
}

func realCtx(t *testing.T) context.Context {
	c, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	t.Cleanup(cancel)
	return c
}

// transcript projects s's transcript, with what a fork copied.
func transcript(t *testing.T, a *Agent, s app.SessionRef) []string {
	t.Helper()
	var out []string
	tr := a.Transcript(s)
	parts := append(tr.Copied, app.Part{Path: tr.Path, Size: -1})
	for _, p := range parts {
		b, err := os.ReadFile(p.Path)
		if err != nil {
			t.Fatal(err)
		}
		if p.Size >= 0 {
			b = b[:p.Size]
		}
		sc := bufio.NewScanner(bytes.NewReader(b))
		sc.Buffer(nil, 16<<20)
		for sc.Scan() {
			items, _ := a.Project(sc.Bytes())
			for _, it := range items {
				out = append(out, it.GetId()+"="+show(it))
			}
		}
	}
	return out
}

func TestRealTurnWithApprovalLandsInRollout(t *testing.T) {
	a := realAgent(t)
	s := realSession(t)
	r := &recorder{answer: optionAllow}
	if err := a.Turn(realCtx(t), s, app.Prompt{Text: "make a file"}, r); err != nil {
		t.Fatal(err)
	}
	if len(r.bound) != 1 {
		t.Fatalf("bound %q", r.bound)
	}
	s.Native = r.bound[0]
	if len(r.asked) != 1 || !strings.Contains(r.asked[0].GetPermission().GetTitle(), "touch made-by-codex") {
		t.Fatalf("asked %v", r.asked)
	}
	tr := transcript(t, a, s)
	joined := strings.Join(tr, "\n")
	for _, want := range []string{"=user:make a file", "=call:", "touch made-by-codex", "=result:", "=think:Considering make a file", "=agent:Done: make a file"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("rollout lacks %q:\n%s", want, joined)
		}
	}
	// Every finished live item is in the rollout under the same id and
	// content, so the transcript's copy replaces it.
	inRollout := map[string]bool{}
	for _, it := range tr {
		inRollout[it] = true
	}
	last := map[string]string{}
	for _, l := range r.live {
		id, _, _ := strings.Cut(l, "=")
		last[id] = l
	}
	if len(last) < 4 {
		t.Fatalf("only %d live items: %q", len(last), r.live)
	}
	for id, l := range last {
		if !inRollout[l] {
			t.Errorf("live %s not in rollout as %q", id, l)
		}
	}
	t.Logf("live items %d, rollout items %d:\n%s", len(last), len(tr), joined)

	// A new connection resumes the thread.
	a.Close()
	r2 := &recorder{answer: optionAllow}
	if err := a.Turn(realCtx(t), s, app.Prompt{Text: "again"}, r2); err != nil {
		t.Fatal(err)
	}
	if len(r2.bound) != 0 || !strings.Contains(strings.Join(transcript(t, a, s), "\n"), "=agent:Done: again") {
		t.Fatalf("second turn: bound %q", r2.bound)
	}
}

func TestRealCancelInterruptsTurn(t *testing.T) {
	a := realAgent(t)
	s := realSession(t)
	c, cancel := context.WithCancel(realCtx(t))
	cancelled := make(chan time.Time, 1)
	r := &recorder{onLive: func() {
		time.AfterFunc(200*time.Millisecond, func() { cancelled <- time.Now(); cancel() })
	}}
	if err := a.Turn(c, s, app.Prompt{Text: "hang"}, r); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
	// Ending well before the grace period means Codex ended the turn.
	d := time.Since(<-cancelled)
	if d > interruptGrace/2 {
		t.Fatalf("took %v after cancelling", d)
	}
	t.Logf("turn ended %v after cancelling", d)
	s.Native = r.bound[0]
	if tr := strings.Join(transcript(t, a, s), "\n"); !strings.Contains(tr, "/interrupted=interrupted:") {
		t.Fatalf("no interruption in the rollout:\n%s", tr)
	}
}

// Codex 0.163 replies {} to thread/compact/start before it sends the
// compaction's turn/started, with only thread/status/changed in between;
// the id comes from that notification alone.
func TestRealCompactionIsShown(t *testing.T) {
	a := realAgent(t)
	s := realSession(t)
	s.IdleCompact = true
	r := &recorder{answer: optionAllow}
	if err := a.Turn(realCtx(t), s, app.Prompt{Text: "search"}, r); err != nil {
		t.Fatal(err)
	}
	s.Native = r.bound[0]
	r = &recorder{}
	if err := a.Compact(realCtx(t), s, r); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(r.live, "\n"), "=compaction:") {
		t.Fatalf("no live compaction: %q", r.live)
	}
	for c := realCtx(t); ; {
		if tr := strings.Join(transcript(t, a, s), "\n"); strings.Contains(tr, "=compaction:") {
			break
		}
		select {
		case <-c.Done():
			t.Fatal("no compaction in the rollout")
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// Codex 0.163 accepts turn/interrupt for a compaction turn and ends it as
// interrupted. The fake model holds the compaction request open so that the
// interrupt, not the model, ends it.
func TestRealCompactionCancels(t *testing.T) {
	var compact atomic.Bool
	a := realAgentWithModel(t, func(w http.ResponseWriter, r *http.Request) {
		if !compact.Load() {
			fakeModel(w, r)
			return
		}
		w.Header().Set("content-type", "text/event-stream")
		fmt.Fprint(w, "event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_compact\"}}\n\n")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	})
	s := realSession(t)
	r := &recorder{}
	if err := a.Turn(realCtx(t), s, app.Prompt{Text: "search"}, r); err != nil {
		t.Fatal(err)
	}
	s.Native = r.bound[0]
	compact.Store(true)
	c, cancel := context.WithCancel(realCtx(t))
	defer cancel()
	cancelled := make(chan time.Time, 1)
	var once sync.Once
	r = &recorder{onLive: func() {
		once.Do(func() {
			time.AfterFunc(200*time.Millisecond, func() { cancelled <- time.Now(); cancel() })
		})
	}}
	if err := a.Compact(c, s, r); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
	if d := time.Since(<-cancelled); d > interruptGrace/2 {
		t.Fatalf("took %v after cancelling", d)
	}
}

func TestRealHistoryResumeAndFork(t *testing.T) {
	a := realAgent(t)
	// A thread started without Vandra.
	outside := realSession(t)
	cmd := exec.Command("codex", "exec", "--skip-git-repo-check", "-C", outside.Cwd, "from outside")
	cmd.Env = a.env()
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("codex exec: %v\n%s", err, b)
	}
	// And one started here.
	mine := realSession(t)
	r := &recorder{answer: optionAllow}
	if err := a.Turn(realCtx(t), mine, app.Prompt{Text: "mine"}, r); err != nil {
		t.Fatal(err)
	}
	mine.Native = r.bound[0]

	past, err := a.History(realCtx(t), 10)
	if err != nil {
		t.Fatal(err)
	}
	byCwd := map[string]app.Past{}
	for _, p := range past {
		byCwd[p.Cwd] = p
	}
	t.Logf("history %+v", past)
	ext, ok := byCwd[outside.Cwd]
	if !ok || ext.Title != "from outside" || byCwd[mine.Cwd].Native != mine.Native {
		t.Fatalf("history %+v", past)
	}

	// Continue the outside thread in place, under Vandra's policy.
	outside.Native = ext.Native
	r = &recorder{answer: optionAllow}
	if err := a.Turn(realCtx(t), outside, app.Prompt{Text: "continued"}, r); err != nil {
		t.Fatal(err)
	}
	if tr := strings.Join(transcript(t, a, outside), "\n"); len(r.bound) != 0 || !strings.Contains(tr, "=user:from outside") || !strings.Contains(tr, "=agent:Done: continued") {
		t.Fatalf("bound %q, rollout:\n%s", r.bound, tr)
	}

	// Fork mine; the original stays as it was.
	fork := app.SessionRef{ID: "f", Cwd: mine.Cwd, ForkFrom: mine.Native}
	r = &recorder{answer: optionAllow}
	if err := a.Turn(realCtx(t), fork, app.Prompt{Text: "forked"}, r); err != nil {
		t.Fatal(err)
	}
	if len(r.bound) != 1 || r.bound[0] == mine.Native {
		t.Fatalf("bound %q", r.bound)
	}
	fork.Native = r.bound[0]
	tr := strings.Join(transcript(t, a, fork), "\n")
	if !strings.Contains(tr, "=user:mine") || !strings.Contains(tr, "=agent:Done: forked") {
		t.Fatalf("fork rollout:\n%s", tr)
	}
	if orig := strings.Join(transcript(t, a, mine), "\n"); strings.Contains(orig, "forked") {
		t.Fatalf("original changed:\n%s", orig)
	}
	t.Logf("fork rollout:\n%s", tr)
}

// A turn still running when its connection dropped is ended before the
// next prompt, which Codex would otherwise add to it.
func TestRealStaleTurnIsEndedBeforeTheNext(t *testing.T) {
	a := realAgent(t)
	s := realSession(t)
	began := make(chan struct{})
	var once sync.Once
	r := &recorder{onLive: func() { once.Do(func() { close(began) }) }}
	errc := make(chan error, 1)
	go func() { errc <- a.Turn(realCtx(t), s, app.Prompt{Text: "hang"}, r) }()
	<-began
	a.Close()
	if err := <-errc; err == nil {
		t.Fatal("turn survived its connection")
	}
	s.Native = r.bound[0]
	// At another level: the running thread reports the old one on resume.
	s.Permission = "full"
	r2 := &recorder{answer: optionAllow}
	if err := a.Turn(realCtx(t), s, app.Prompt{Text: "again"}, r2); err != nil {
		t.Fatal(err)
	}
	rp, err := a.connect(realCtx(t))
	if err != nil {
		t.Fatal(err)
	}
	var page struct {
		Data []struct {
			Status string `json:"status"`
		} `json:"data"`
	}
	if err := rp.call(realCtx(t), "thread/turns/list", map[string]any{"threadId": s.Native, "limit": 5, "itemsView": "notLoaded"}, &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Data) != 2 || page.Data[0].Status != "completed" || page.Data[1].Status != "interrupted" {
		t.Fatalf("turns %+v", page.Data)
	}
}

// Each turn runs at the session's level, on a thread already loaded and on
// one resumed from a new connection. In Docker, Codex's sandbox cannot run
// commands, so a command that runs is one outside it.
func TestRealTurnsRunAtTheSessionsLevel(t *testing.T) {
	a := realAgent(t)
	s := realSession(t)
	run := func(level, file string) (made bool, asked int) {
		t.Helper()
		s.Permission = level
		r := &recorder{answer: optionDeny}
		if err := a.Turn(realCtx(t), s, app.Prompt{Text: "plain " + file}, r); err != nil {
			t.Fatal(err)
		}
		if s.Native == "" {
			s.Native = r.bound[0]
		}
		if r.applied != 1 {
			t.Fatalf("applied %d", r.applied)
		}
		_, err := os.Stat(filepath.Join(s.Cwd, file))
		return err == nil, len(r.asked)
	}
	if made, asked := run("full", "a"); !made || asked != 0 {
		t.Fatalf("full: made %v, asked %d", made, asked)
	}
	if made, _ := run("read-only", "b"); made {
		t.Fatal("read-only: ran outside the sandbox")
	}
	a.Close()
	// The daemon kept the thread at read-only; the resumed turn sets full.
	if made, asked := run("full", "c"); !made || asked != 0 {
		t.Fatalf("full after resuming: made %v, asked %d", made, asked)
	}
	a.Close()
	if made, _ := run("workspace", "d"); made {
		t.Fatal("workspace after resuming: ran outside the sandbox")
	}
}

// Deny and stop ends the turn as Codex's own prompt does, and the turn
// ends normally.
func TestRealDenyAndStop(t *testing.T) {
	a := realAgent(t)
	s := realSession(t)
	r := &recorder{answer: optionStop}
	if err := a.Turn(realCtx(t), s, app.Prompt{Text: "make a file"}, r); err != nil {
		t.Fatalf("a turn the user stopped failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(s.Cwd, "made-by-codex")); err == nil {
		t.Fatal("denied command ran")
	}
	s.Native = r.bound[0]
	if tr := strings.Join(transcript(t, a, s), "\n"); strings.Contains(tr, "=agent:Done") {
		t.Fatalf("the turn went on:\n%s", tr)
	}
	if err := a.Turn(realCtx(t), s, app.Prompt{Text: "plain x"}, &recorder{}); err != nil {
		t.Fatalf("next turn: %v", err)
	}
}

// The message given with a denial reaches the model with it.
func TestRealDenialMessageReachesTheModel(t *testing.T) {
	a := realAgent(t)
	s := realSession(t)
	r := &recorder{replies: []app.Answer{{Option: optionDeny, Message: "try another way"}}, answer: optionDeny}
	if err := a.Turn(realCtx(t), s, app.Prompt{Text: "make a file"}, r); err != nil {
		t.Fatal(err)
	}
	s.Native = r.bound[0]
	tr := strings.Join(transcript(t, a, s), "\n")
	t.Logf("asked %d times:\n%s", len(r.asked), tr)
	if !strings.Contains(tr, "=user:try another way") || !strings.Contains(tr, "=agent:Done: try another way") {
		t.Fatalf("the model did not get the message:\n%s", tr)
	}
}

func TestRealPatchMCPAndSearchItems(t *testing.T) {
	a := realAgent(t)
	s := realSession(t)
	r := &recorder{answer: optionAllow}
	for _, prompt := range []string{"patch", "mcp", "search"} {
		if err := a.Turn(realCtx(t), s, app.Prompt{Text: prompt}, r); err != nil {
			t.Fatal(err)
		}
		if s.Native == "" {
			s.Native = r.bound[0]
		}
	}
	tr := transcript(t, a, s)
	joined := strings.Join(tr, "\n")
	for _, want := range []string{
		":apply_patch:TOOL_KIND_EDIT:" + s.Cwd + "/hello.txt:[FILE_CHANGE_KIND_ADD " + s.Cwd + `/hello.txt "hi\n"  false]`,
		`:mcp__echo__echo:TOOL_KIND_UNSPECIFIED:echo: echo:{"text":"hello"}`, ":false:echo: hello",
		`:web_search:TOOL_KIND_FETCH:vandra agents:{"query":"vandra agents"}`,
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("rollout lacks %q:\n%s", want, joined)
		}
	}
	inRollout := map[string]bool{}
	for _, it := range tr {
		inRollout[it] = true
	}
	last := map[string]string{}
	for _, l := range r.live {
		id, _, _ := strings.Cut(l, "=")
		last[id] = l
	}
	shown := strings.Join(slices.Collect(maps.Values(last)), "\n")
	for _, tool := range []string{":apply_patch:", ":mcp__echo__echo:", ":web_search:", "/result=result:"} {
		if !strings.Contains(shown, tool) {
			t.Errorf("no live %s item:\n%s", tool, shown)
		}
	}
	for id, l := range last {
		if !inRollout[l] {
			t.Errorf("live %s not in rollout as %q", id, l)
		}
	}
}

func TestRealUsageIsRead(t *testing.T) {
	a := realAgent(t)
	s := realSession(t)
	// One request, then two: the command, and the reply once it ran.
	for _, p := range []string{"search", "make a file"} {
		r := &recorder{answer: optionAllow}
		if err := a.Turn(realCtx(t), s, app.Prompt{Text: p}, r); err != nil {
			t.Fatal(err)
		}
		if s.Native == "" {
			s.Native = r.bound[0]
		}
	}
	files, err := a.Ledger(realCtx(t))
	if err != nil || len(files) != 1 || files[0].Native != s.Native {
		t.Fatalf("ledger %+v, %v", files, err)
	}
	b, err := os.ReadFile(files[0].Path)
	if err != nil {
		t.Fatal(err)
	}
	m := a.Meter()
	var got []app.Usage
	for _, l := range bytes.Split(b, []byte("\n")) {
		got = append(got, m.Line(l)...)
	}
	ids := map[string]bool{}
	for _, u := range got {
		ids[u.ID] = true
		if u.Provider != "fake" || u.Model != "fake-model" || u.Cwd != s.Cwd || u.At.IsZero() ||
			u.Tokens != (app.Tokens{Input: 400, CacheRead: 600, Output: 50}) {
			t.Errorf("usage %+v", u)
		}
	}
	if len(got) != 3 || len(ids) != 3 || ids[""] {
		t.Fatalf("%d requests read, %d ids: %+v", len(got), len(ids), got)
	}
}

func TestRealTurnsUseTheModelChosen(t *testing.T) {
	a := realAgent(t)
	models, err := a.Models(realCtx(t))
	if err != nil {
		t.Fatal(err)
	}
	if len(models) < 2 || models[0].GetId() != "" || models[0].GetDescription() != "fake-model" {
		t.Fatalf("models %v", models)
	}
	pick := models[1]
	efforts := pick.GetEfforts()
	t.Logf("picked %s, efforts %v", pick.GetId(), efforts)
	last := func() string {
		asked.Lock()
		defer asked.Unlock()
		l := asked.list[len(asked.list)-1]
		asked.list = nil
		return l
	}
	s := realSession(t)
	// Some efforts Codex turns into others, as "ultra" into delegation at
	// "xhigh"; "high" reaches the model as it is.
	s.Model, s.Effort = pick.GetId(), "high"
	r := &recorder{}
	if err := a.Turn(realCtx(t), s, app.Prompt{Text: "hi"}, r); err != nil {
		t.Fatal(err)
	}
	if got, want := last(), s.Model+"/"+s.Effort; got != want {
		t.Fatalf("asked %s, want %s", got, want)
	}
	// Back to the default model, which Codex would not go back to by
	// itself. Its effort is unknown, so the thread keeps "high".
	s.Native, s.Model, s.Effort = r.bound[0], "", ""
	if err := a.Turn(realCtx(t), s, app.Prompt{Text: "hi"}, &recorder{}); err != nil {
		t.Fatal(err)
	}
	if got := last(); got != "fake-model/high" {
		t.Fatalf("asked %s after going back to the default", got)
	}
	// An effort named goes with it.
	s.Effort = "low"
	if err := a.Turn(realCtx(t), s, app.Prompt{Text: "hi"}, &recorder{}); err != nil {
		t.Fatal(err)
	}
	if got := last(); got != "fake-model/low" {
		t.Fatalf("asked %s", got)
	}
}

func TestRealTurnsUseTheProviderChosen(t *testing.T) {
	a := realAgent(t)
	type seenReq struct {
		auth string
		body string
	}
	var mu sync.Mutex
	var reqs []seenReq
	requested := make(chan struct{}, 16)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(bytes.NewReader(raw))
		mu.Lock()
		reqs = append(reqs, seenReq{auth: r.Header.Get("Authorization"), body: string(raw)})
		mu.Unlock()
		select {
		case requested <- struct{}{}:
		default:
		}
		fakeModel(w, r)
	})}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	provider := func(id, key string) *app.Provider {
		file := filepath.Join(t.TempDir(), id)
		if err := os.WriteFile(file, []byte(key), 0o600); err != nil {
			t.Fatal(err)
		}
		return &app.Provider{ID: id, Name: "Relay " + id, Kind: apppb.ProviderKind_PROVIDER_KIND_ENDPOINT,
			BaseURL: "http://" + ln.Addr().String() + "/v1", SecretFile: file}
	}
	seen := func() ([]string, []string) {
		mu.Lock()
		defer mu.Unlock()
		var keys, bodies []string
		for _, r := range reqs {
			keys = append(keys, r.auth)
			bodies = append(bodies, r.body)
		}
		reqs = nil
		return keys, bodies
	}
	drain := func() {
		for {
			select {
			case <-requested:
			default:
				return
			}
		}
	}
	s := realSession(t)
	s.Provider = provider("a", "key-a")
	r := &recorder{}
	if err := a.Turn(realCtx(t), s, app.Prompt{Text: "alpha-secret-history search"}, r); err != nil {
		t.Fatal(err)
	}
	s.Native = r.bound[0]
	// Switch custom A -> custom B: must start a fresh thread without leaking
	// provider A's history or credentials.
	s.Provider = provider("b", "key-b")
	switchedB := &recorder{}
	if err := a.Turn(realCtx(t), s, app.Prompt{Text: "beta-secret-history search"}, switchedB); err != nil {
		t.Fatal(err)
	}
	if len(switchedB.handoffs) != 1 || switchedB.handoffs[0] == s.Native {
		t.Fatalf("expected fresh handoff from %q to provider b, got handoffs=%v bound=%v", s.Native, switchedB.handoffs, switchedB.bound)
	}
	s.Native = switchedB.handoffs[0]
	keys, bodies := seen()
	if !slices.Equal(keys, []string{"Bearer key-a", "Bearer key-b"}) {
		t.Fatalf("keys %v", keys)
	}
	if strings.Contains(bodies[1], "alpha-secret-history") || strings.Contains(bodies[1], "key-a") {
		t.Fatalf("provider b received prior provider history or secret")
	}
	// Leave a provider turn running without a Vandra turn following it.
	drain()
	left := &recorder{}
	c, detach := context.WithCancelCause(realCtx(t))
	ended := make(chan error, 1)
	go func() { ended <- a.Turn(c, s, app.Prompt{Text: "hang"}, left) }()
	<-requested
	detach(app.ErrDetached)
	if err := <-ended; !errors.Is(err, app.ErrDetached) {
		t.Fatalf("detached turn: %v", err)
	}
	if got, _ := seen(); !slices.Equal(got, []string{"Bearer key-b"}) {
		t.Fatalf("leftover turn keys %v", got)
	}
	// Switch custom B -> Codex's own provider on a new connection (after Node
	// restart): the daemon still has the thread with provider b.
	a.Close()
	s.Provider = nil
	backOwn := &recorder{}
	if err := a.Turn(realCtx(t), s, app.Prompt{Text: "own-secret-history search"}, backOwn); err != nil {
		t.Fatal(err)
	}
	if len(backOwn.handoffs) != 1 || backOwn.handoffs[0] == s.Native {
		t.Fatalf("expected fresh handoff back to own provider, got handoffs=%v bound=%v", backOwn.handoffs, backOwn.bound)
	}
	s.Native = backOwn.handoffs[0]
	if got, _ := seen(); len(got) != 0 {
		t.Fatalf("Codex's own provider went to the relay: %v", got)
	}
	// Switch Codex's own provider -> custom C after reconnect too: must start
	// a fresh thread without leaking own-provider history or earlier keys.
	a.Close()
	provC := provider("c", "key-c")
	s.Provider = provC
	switchedC := &recorder{}
	if err := a.Turn(realCtx(t), s, app.Prompt{Text: "gamma-turn search"}, switchedC); err != nil {
		t.Fatal(err)
	}
	if len(switchedC.handoffs) != 1 || switchedC.handoffs[0] == s.Native {
		t.Fatalf("expected fresh handoff from own to provider c, got handoffs=%v bound=%v", switchedC.handoffs, switchedC.bound)
	}
	s.Native = switchedC.handoffs[0]
	keysC, bodiesC := seen()
	if !slices.Equal(keysC, []string{"Bearer key-c"}) {
		t.Fatalf("own->custom keys %v", keysC)
	}
	for _, leaked := range []string{"own-secret-history", "alpha-secret-history", "beta-secret-history", "key-a", "key-b"} {
		if strings.Contains(bodiesC[0], leaked) {
			t.Fatalf("provider c received leaked content %q", leaked)
		}
	}
	// Same-provider explicit fork succeeds on provider C.
	fSame := realSession(t)
	fSame.ForkFrom, fSame.Provider = s.Native, provC
	if err := a.Turn(realCtx(t), fSame, app.Prompt{Text: "search"}, &recorder{}); err != nil {
		t.Fatal(err)
	}
	if got, _ := seen(); !slices.Equal(got, []string{"Bearer key-c"}) {
		t.Fatalf("same-provider fork keys %v", got)
	}
	// Cross-provider explicit fork is refused with zero requests to provider D
	// so provider C's conversation history is never leaked to provider D.
	fCross := realSession(t)
	fCross.ForkFrom, fCross.Provider = s.Native, provider("d", "key-d")
	if err := a.Turn(realCtx(t), fCross, app.Prompt{Text: "search"}, &recorder{}); err == nil || !strings.Contains(err.Error(), "cannot fork thread") {
		t.Fatalf("expected cross-provider fork refusal, got %v", err)
	}
	if gotKeys, gotBodies := seen(); len(gotKeys) != 0 || len(gotBodies) != 0 {
		t.Fatalf("cross-provider fork sent requests to provider d: keys=%v bodies=%d", gotKeys, len(gotBodies))
	}
}

func TestRealTurnSendsImagesAndNamesOtherFiles(t *testing.T) {
	a := realAgent(t)
	s := realSession(t)
	dir := t.TempDir()
	var png bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	if err := pngenc.Encode(&png, img); err != nil {
		t.Fatal(err)
	}
	shot, notes := filepath.Join(dir, "shot.png"), filepath.Join(dir, "notes.txt")
	_ = os.WriteFile(shot, png.Bytes(), 0o600)
	_ = os.WriteFile(notes, []byte("plant pears"), 0o600)
	p := app.Prompt{Text: "plain looked", Files: []app.File{
		{Name: "shot.png", MediaType: "image/png", Size: int64(png.Len()), Path: shot},
		{Name: "notes.txt", MediaType: "text/plain; charset=utf-8", Size: 11, Path: notes},
	}}
	r := &recorder{}
	if err := a.Turn(realCtx(t), s, p, r); err != nil {
		t.Fatal(err)
	}
	s.Native = r.bound[0]
	asked.Lock()
	parts := strings.Join(asked.parts, " ")
	asked.Unlock()
	if !strings.Contains(parts, "input_image:data:image/png;base64") {
		t.Fatalf("the model got %s", parts)
	}
	// The user's item, live and in the rollout, has the image and names
	// the other file.
	want := "=user:plain looked\n\n[Attached: " + notes + "][1 image]"
	var live string
	for _, l := range r.live {
		if strings.Contains(l, "=user:") {
			live = l
		}
	}
	if !strings.HasSuffix(live, want) {
		t.Errorf("live user item %q, want …%q", live, want)
	}
	joined := strings.Join(transcript(t, a, s), "\n")
	if !strings.Contains(joined, want) {
		t.Errorf("rollout lacks %q:\n%s", want, joined)
	}
}

func TestRealImagesSitInTheTextAsSent(t *testing.T) {
	a := realAgent(t)
	s := realSession(t)
	var png bytes.Buffer
	if err := pngenc.Encode(&png, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	shot := filepath.Join(t.TempDir(), "shot.png")
	_ = os.WriteFile(shot, png.Bytes(), 0o600)
	text := "plain compare this with that"
	p := app.Prompt{Text: text, Files: []app.File{
		{Name: "a.png", MediaType: "image/png", Size: int64(png.Len()), Path: shot, At: len("plain compare this")},
		{Name: "b.png", MediaType: "image/png", Size: int64(png.Len()), Path: shot, At: len(text)},
	}}
	r := &recorder{}
	if err := a.Turn(realCtx(t), s, p, r); err != nil {
		t.Fatal(err)
	}
	s.Native = r.bound[0]
	asked.Lock()
	parts := strings.Join(asked.parts, " ")
	asked.Unlock()
	t.Logf("the model got %s", parts)
	first, second := strings.Index(parts, "input_image"), strings.LastIndex(parts, "input_image")
	if first < 0 || first == second || !strings.Contains(parts[first:second], "input_text") {
		t.Fatalf("the model got %s", parts)
	}
	// Read back from the rollout, each where it was put.
	data, err := os.ReadFile(a.Transcript(s).Path)
	if err != nil {
		t.Fatal(err)
	}
	var at []uint32
	for _, line := range bytes.Split(data, []byte("\n")) {
		items, _ := a.Project(line)
		for _, it := range items {
			if u := it.GetUser(); u.GetText() == text {
				at = nil
				for _, im := range u.GetImages() {
					at = append(at, im.GetAt())
				}
			}
		}
	}
	if !slices.Equal(at, []uint32{uint32(len("plain compare this")), uint32(len(text))}) {
		t.Fatalf("read back at %v", at)
	}
}

func TestRealPlanIsShown(t *testing.T) {
	a := realAgent(t)
	s := realSession(t)
	r := &recorder{}
	if err := a.Turn(realCtx(t), s, app.Prompt{Text: "plan"}, r); err != nil {
		t.Fatal(err)
	}
	s.Native = r.bound[0]
	const want = "plan:true:Write the tests/IN_PROGRESS,Fix the parser/PENDING"
	var inRollout []string
	for _, l := range transcript(t, a, s) {
		if strings.HasPrefix(l, "plan:call_") {
			inRollout = append(inRollout, l)
		}
	}
	if len(inRollout) != 1 || !strings.HasSuffix(inRollout[0], "="+want) {
		t.Fatalf("rollout plans %q", inRollout)
	}
	var live []string
	for _, l := range r.live {
		if strings.HasPrefix(l, "plan-live:") {
			live = append(live, l)
		}
	}
	if len(live) != 1 || !strings.HasSuffix(live[0], "="+want) {
		t.Fatalf("live plans %q", live)
	}
}

func TestRealSkillsAreCommandsAndReachTheModel(t *testing.T) {
	a := realAgent(t)
	s := realSession(t)
	const repoName, userName = "synthetic-repo-skill", "synthetic-user-skill"
	const body = "The synthetic amber lantern skill has been invoked."
	writeSkill := func(root, name, text string) {
		t.Helper()
		dir := filepath.Join(root, "skills", name)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		content := "---\nname: " + name + "\ndescription: A synthetic test skill\n---\n" + text + "\n"
		if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeSkill(filepath.Join(s.Cwd, ".codex"), repoName, body)
	writeSkill(a.Home, userName, "The synthetic user skill has been invoked.")
	checkGlobal := func() {
		t.Helper()
		commands, err := a.Commands(realCtx(t))
		if err != nil {
			t.Fatal(err)
		}
		if !slices.ContainsFunc(commands, func(c *apppb.Command) bool { return c.GetName() == userName }) ||
			slices.ContainsFunc(commands, func(c *apppb.Command) bool { return c.GetName() == repoName }) {
			t.Fatalf("global commands %v", commands)
		}
	}
	checkGlobal()
	r := &recorder{answer: optionAllow}
	if err := a.Turn(realCtx(t), s, app.Prompt{Text: "/" + repoName + " do it"}, r); err != nil {
		t.Fatal(err)
	}
	if len(r.commands) == 0 || !slices.ContainsFunc(r.commands[0], func(c *apppb.Command) bool { return c.GetName() == repoName }) ||
		!slices.ContainsFunc(r.commands[0], func(c *apppb.Command) bool { return c.GetName() == userName }) {
		t.Fatalf("session commands %v", r.commands)
	}
	asked.Lock()
	texts := slices.Clone(asked.texts)
	asked.Unlock()
	if !strings.Contains(strings.Join(texts, "\n"), body) || !slices.Contains(texts, "do it") {
		t.Fatalf("model input lacks skill body or prompt: %q", texts)
	}
	s.Native = r.bound[0]
	if tr := strings.Join(transcript(t, a, s), "\n"); !strings.Contains(tr, "=user:/"+repoName+" do it") {
		t.Fatalf("transcript %s", tr)
	}
	checkGlobal()
}

func TestRealAccountReadWithoutLogin(t *testing.T) {
	a := realAgent(t)
	ctx := realCtx(t)
	r, err := a.connect(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var raw map[string]json.RawMessage
	if err := r.call(ctx, "account/read", map[string]any{}, &raw); err != nil {
		t.Fatal(err)
	}
	if string(raw["account"]) != "null" {
		t.Fatalf("unexpected account in throwaway home: %s", raw["account"])
	}
	var requiresAuth *bool
	if err := json.Unmarshal(raw["requiresOpenaiAuth"], &requiresAuth); err != nil || requiresAuth == nil {
		t.Fatalf("account/read requiresOpenaiAuth %s, error %v", raw["requiresOpenaiAuth"], err)
	}
}

func TestRealForkAtAnItemKeepsItsTurn(t *testing.T) {
	a := realAgent(t)
	mine := realSession(t)
	for _, prompt := range []string{"first", "second"} {
		r := &recorder{answer: optionAllow}
		if err := a.Turn(realCtx(t), mine, app.Prompt{Text: prompt}, r); err != nil {
			t.Fatal(err)
		}
		if len(r.bound) > 0 {
			mine.Native = r.bound[0]
		}
	}
	var at string
	for _, line := range transcript(t, a, mine) {
		if id, rest, ok := strings.Cut(line, "="); ok && rest == "agent:Done: first" {
			at = id
		}
	}
	if at == "" {
		t.Fatalf("no reply to the first turn:\n%s", strings.Join(transcript(t, a, mine), "\n"))
	}

	missing := app.SessionRef{ID: "m", Cwd: mine.Cwd, ForkFrom: mine.Native, ForkAt: "no-such-item"}
	if err := a.Turn(realCtx(t), missing, app.Prompt{Text: "x"}, &recorder{answer: optionAllow}); err == nil {
		t.Fatal("forked at an item that is not there")
	}

	fork := app.SessionRef{ID: "f", Cwd: mine.Cwd, ForkFrom: mine.Native, ForkAt: at}
	r := &recorder{answer: optionAllow}
	if err := a.Turn(realCtx(t), fork, app.Prompt{Text: "forked"}, r); err != nil {
		t.Fatal(err)
	}
	fork.Native = r.bound[0]
	tr := strings.Join(transcript(t, a, fork), "\n")
	t.Logf("fork rollout:\n%s", tr)
	if !strings.Contains(tr, "=user:first") || strings.Contains(tr, "second") || !strings.Contains(tr, "=agent:Done: forked") {
		t.Fatalf("fork rollout:\n%s", tr)
	}
}

func TestRealSubagentAsksAndShows(t *testing.T) {
	a := realAgent(t)
	s := realSession(t)
	r := &recorder{answer: optionAllow}
	if err := a.Turn(realCtx(t), s, app.Prompt{Text: "delegate"}, r); err != nil {
		t.Fatal(err)
	}
	s.Native = r.bound[0]
	// The subagent's request reached the user, who allowed it.
	if len(r.asked) != 1 || r.asked[0].GetPermission().GetDetail() != "May the subagent?" {
		t.Fatalf("asked %v", r.asked)
	}
	if _, err := os.Stat(filepath.Join(s.Cwd, "spawned")); err != nil {
		t.Fatalf("the subagent's command did not run: %v", err)
	}
	tr := transcript(t, a, s)
	joined := strings.Join(tr, "\n")
	var spawn string
	for _, l := range tr {
		if strings.Contains(l, ":spawn_agent:TOOL_KIND_DELEGATE:child spawned:") {
			spawn, _, _ = strings.Cut(l, "=")
		}
	}
	if spawn == "" || !strings.Contains(joined, ":wait_agent:") || !strings.Contains(joined, ":false:completed: Done: child spawned") {
		t.Fatalf("rollout:\n%s", joined)
	}
	// The subagent ran on as its thread's task until the wait saw it end.
	var thread string
	for _, l := range tr {
		if rest, ok := strings.CutPrefix(l, spawn+"/result="); ok {
			_, task, _ := strings.Cut(rest, "[task ")
			thread = strings.TrimSuffix(task, "]")
		}
	}
	if thread == "" || !strings.Contains(joined, "/ended/"+thread+"=task:"+thread+":COMPLETED") {
		t.Fatalf("no task of the subagent's thread %q started and ended:\n%s", thread, joined)
	}
	last := map[string]string{}
	for _, l := range r.live {
		id, _, _ := strings.Cut(l, "=")
		last[id] = l
	}
	for _, l := range tr {
		id, _, _ := strings.Cut(l, "=")
		if live, ok := last[id]; ok && live != l {
			t.Errorf("live %q, rollout %q", live, l)
		}
	}
	// What the subagent did, read by a Node that has not seen the call.
	fresh := &Agent{Command: "codex", Home: a.Home}
	items, ok, err := fresh.Subagent(realCtx(t), s, spawn)
	got := render(items)
	if err != nil || !ok || !strings.Contains(got, "user:child spawned") || !strings.Contains(got, ":shell:TOOL_KIND_EXECUTE:touch spawned:") ||
		!strings.Contains(got, "agent:Done: child spawned") {
		t.Fatalf("subagent: ok %v, %v:\n%s", ok, err, got)
	}
}

// A thread records the branch its directory was on; once that directory
// is removed and made again at the same path, it goes on there, whether
// the daemon has it loaded on this connection or from an earlier one.
func TestRealBranchIsListedAndTheThreadResumesInPlace(t *testing.T) {
	a := realAgent(t)
	s := realSession(t)
	// Outside the sandbox, which cannot run commands in Docker.
	s.Permission = "full"
	for _, args := range [][]string{{"init", "-q", "-b", "topic"},
		{"-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-q", "--allow-empty", "-m", "initial"}} {
		if b, err := exec.Command("git", append([]string{"-C", s.Cwd}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, b)
		}
	}
	r := &recorder{answer: optionAllow}
	if err := a.Turn(realCtx(t), s, app.Prompt{Text: "plain first"}, r); err != nil {
		t.Fatal(err)
	}
	s.Native = r.bound[0]
	past, err := a.History(realCtx(t), 10)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(past, func(p app.Past) bool { return p.Native == s.Native })
	if i < 0 || past[i].Branch != "topic" {
		t.Fatalf("history %+v", past)
	}
	for _, made := range []string{"loaded", "again"} {
		if err := os.RemoveAll(s.Cwd); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(s.Cwd, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := a.Turn(realCtx(t), s, app.Prompt{Text: "plain " + made}, &recorder{answer: optionAllow}); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(filepath.Join(s.Cwd, made)); err != nil {
			t.Fatalf("not run in the directory made again: %v", err)
		}
		a.Close()
	}
	if tr := strings.Join(transcript(t, a, s), "\n"); !strings.Contains(tr, "=user:plain first") || !strings.Contains(tr, "=agent:Done: plain again") {
		t.Fatalf("rollout:\n%s", tr)
	}
}
