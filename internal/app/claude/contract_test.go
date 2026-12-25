package claude

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	pngenc "image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/internal/bridgewire"
	"github.com/openvandra/vandra/internal/apppb"
)

// The contract tests run the real claude command against a local stand-in
// for the Messages API, with a throwaway home and configuration and a
// placeholder key, so no request reaches Anthropic and no account is used.
// Run them with VANDRA_CLAUDE_CONTRACT=1 when Claude Code changes.

// mockAPI answers Messages API requests by the text block starting with
// "P:", which tests use for prompts since Claude Code adds blocks of its own:
// a tool call for "use a tool", questions for "ask a question", a plan for
// "exit plan", a slow reply for "slow", a reply cut short at the token limit
// for "cut short", a refusal for "refuse", a summary when Claude Code
// compacts, and an echo otherwise.
type mockAPI struct {
	mu    sync.Mutex
	paths []string
	tools []json.RawMessage // tool_result blocks it received
	// asked is each request's model and effort, as "model/effort".
	asked []string
	// keys is each Messages request's x-api-key and Authorization.
	keys []string
	// betas is each Messages request's anthropic-beta.
	betas []string
	// bounds is each Messages request's max_tokens.
	bounds []int
	// images are the media types of the images sent with the last prompt.
	images []string
	// prompt is the last prompt's message, block by block: its texts, and
	// "<image>" for each image.
	prompt []string
}

var planFileRE = regexp.MustCompile(`create your plan at (\S+\.md) using`)

func (m *mockAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	m.paths = append(m.paths, r.Method+" "+r.URL.Path)
	if r.URL.Path == "/v1/messages" {
		m.keys = append(m.keys, r.Header.Get("X-Api-Key")+"|"+r.Header.Get("Authorization"))
		m.betas = append(m.betas, strings.Join(r.Header.Values("Anthropic-Beta"), ","))
	}
	m.mu.Unlock()
	if r.URL.Path != "/v1/messages" {
		http.NotFound(w, r)
		return
	}
	body, _ := io.ReadAll(r.Body)

	var req struct {
		Model        string `json:"model"`
		OutputConfig struct {
			Effort string `json:"effort"`
		} `json:"output_config"`
		Stream    bool `json:"stream"`
		MaxTokens int  `json:"max_tokens"`
		Tools     []struct {
			Name string `json:"name"`
		} `json:"tools"`
		Messages []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	m.mu.Lock()
	m.asked = append(m.asked, req.Model+"/"+req.OutputConfig.Effort)
	m.bounds = append(m.bounds, req.MaxTokens)
	m.mu.Unlock()
	// The prompt is the last "P:" block; tool results count only after it,
	// since each request repeats the history.
	last, final := "", ""
	var results []json.RawMessage
	var images []string
	for _, msg := range req.Messages {
		var blocks []map[string]any
		var str string
		if json.Unmarshal(msg.Content, &str) == nil {
			blocks = []map[string]any{{"type": "text", "text": str}}
		} else {
			_ = json.Unmarshal(msg.Content, &blocks)
		}
		if msg.Role == "user" {
			images = nil
		}
		var seq []string
		for _, b := range blocks {
			switch b["type"] {
			case "text":
				text, _ := b["text"].(string)
				seq = append(seq, text)
				if strings.HasPrefix(text, "P:") {
					last, results = text, nil
					m.mu.Lock()
					m.images = images
					m.mu.Unlock()
				}
				final = text
			case "image":
				if msg.Role == "user" {
					src, _ := b["source"].(map[string]any)
					t, _ := src["media_type"].(string)
					images = append(images, t)
					seq = append(seq, "<image>")
				}
			case "tool_result":
				raw, _ := json.Marshal(b)
				results = append(results, raw)
			}
		}
		if msg.Role == "user" && slices.ContainsFunc(seq, func(t string) bool { return strings.HasPrefix(t, "P:") }) {
			m.mu.Lock()
			m.prompt = seq
			m.mu.Unlock()
		}
	}
	if len(results) > 0 {
		m.mu.Lock()
		m.tools = append(m.tools, results...)
		m.mu.Unlock()
	}
	planFile := planFileRE.FindStringSubmatch(string(body))
	switch {
	case strings.Contains(last, "exit plan") && len(results) == 0 && planFile != nil:
		// Plan mode keeps the plan in a file it names.
		last = "write plan " + planFile[1]
	case strings.Contains(last, "exit plan") && len(results) == 1:
	case strings.Contains(last, "keep a plan") && len(results) < 2:
	case len(results) > 0:
		last = "after tool"
	}
	text := "You said: " + last
	var blocks []map[string]any
	stop, written := "end_turn", 5
	switch {
	case strings.Contains(last, "write long"):
		// An answer past the 32k Claude Code assumes for a model it does
		// not know, ended by the model.
		blocks = []map[string]any{{"type": "text", "text": "long:" + strings.Repeat("x", 200_000)}}
		written = 60_000
	case strings.Contains(final, "<summary> block"):
		// Claude Code compacting the conversation.
		blocks = []map[string]any{{"type": "text", "text": "<analysis>Short.</analysis>\n<summary>The user said " + last + "</summary>"}}
	case strings.Contains(last, "cut short"):
		blocks = []map[string]any{{"type": "text", "text": "This reply runs out"}}
		stop = "max_tokens"
	case strings.Contains(last, "refuse"):
		blocks = []map[string]any{{"type": "text", "text": "I can't"}}
		stop = "refusal"
	case strings.Contains(last, "delegate") && len(results) == 0:
		// The tool that starts a subagent, by whichever name it has.
		name := "Task"
		for _, tool := range req.Tools {
			if tool.Name == "Agent" {
				name = "Agent"
			}
		}
		blocks = []map[string]any{{"type": "tool_use", "id": "toolu_delegate", "name": name, "input": map[string]any{
			"description": "Look around", "prompt": "P:sub look around", "subagent_type": "general-purpose"}}}
		stop = "tool_use"
	case strings.Contains(last, "keep a plan"):
		// The task tools where Claude Code offers them, TodoWrite otherwise:
		// a plan of two steps, then the first started.
		// Claude Code defers the task tools, naming them without their
		// schema; they can be called all the same.
		tasks := strings.Contains(string(body), "TaskCreate")
		var name string
		var input map[string]any
		switch {
		case tasks && len(results) == 0:
			name, input = "TaskCreate", map[string]any{"subject": "Write the tests", "description": "Cover the parser", "activeForm": "Writing the tests"}
		case tasks:
			name, input = "TaskUpdate", map[string]any{"taskId": "1", "status": "in_progress"}
		default:
			first := "pending"
			if len(results) == 1 {
				first = "in_progress"
			}
			name, input = "TodoWrite", map[string]any{"todos": []any{
				map[string]any{"content": "Write the tests", "status": first, "activeForm": "Writing the tests"},
				map[string]any{"content": "Fix the parser", "status": "pending", "activeForm": "Fixing the parser"},
			}}
		}
		blocks = []map[string]any{{"type": "tool_use", "id": fmt.Sprintf("toolu_plan_%d", len(results)), "name": name, "input": input}}
		stop = "tool_use"
	case strings.Contains(last, "use a tool"):
		id := "toolu_mock"
		if strings.Contains(last, "again") {
			id += "_again" // a session's tool calls need ids of their own
		}
		blocks = []map[string]any{{"type": "tool_use", "id": id, "name": "Bash", "input": map[string]any{"command": "touch created-by-mock", "description": "Create a file"}}}
		stop = "tool_use"
	case strings.Contains(last, "ask a question"):
		blocks = []map[string]any{{"type": "tool_use", "id": "toolu_question", "name": "AskUserQuestion", "input": map[string]any{"questions": []any{
			map[string]any{"question": "Which database?", "header": "Database", "multiSelect": false, "options": []any{
				map[string]any{"label": "SQLite", "description": "One file"}, map[string]any{"label": "Postgres", "description": "A server"},
			}},
			map[string]any{"question": "Which extras?", "header": "Extras", "multiSelect": true, "options": []any{
				map[string]any{"label": "Docs", "description": "Write docs"}, map[string]any{"label": "Tests", "description": "Write tests"},
			}},
		}}}}
		stop = "tool_use"
	case strings.HasPrefix(last, "write plan "):
		blocks = []map[string]any{{"type": "tool_use", "id": "toolu_write_plan", "name": "Write", "input": map[string]any{
			"file_path": strings.TrimPrefix(last, "write plan "), "content": "# Plan\n\n1. Make the file.\n"}}}
		stop = "tool_use"
	case strings.Contains(last, "exit plan"):
		blocks = []map[string]any{{"type": "tool_use", "id": "toolu_plan", "name": "ExitPlanMode", "input": map[string]any{}}}
		stop = "tool_use"
	default:
		blocks = []map[string]any{{"type": "text", "text": text}}
	}
	if !req.Stream {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "msg_mock", "type": "message", "role": "assistant", "model": "claude-mock", "content": blocks,
			"stop_reason": stop, "stop_sequence": nil, "usage": map[string]any{"input_tokens": 1, "output_tokens": 1},
		})
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	fl := w.(http.Flusher)
	send := func(ev string, data map[string]any) {
		data["type"] = ev
		b, _ := json.Marshal(data)
		_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", ev, b)
		fl.Flush()
	}
	send("message_start", map[string]any{"message": map[string]any{
		"id": fmt.Sprintf("msg_mock_%d", time.Now().UnixNano()), "type": "message", "role": "assistant", "model": "claude-mock",
		"content": []any{}, "stop_reason": nil, "stop_sequence": nil, "usage": map[string]any{"input_tokens": 1, "output_tokens": 1},
	}})
	for i, b := range blocks {
		if b["type"] == "tool_use" {
			input, _ := json.Marshal(b["input"])
			send("content_block_start", map[string]any{"index": i, "content_block": map[string]any{"type": "tool_use", "id": b["id"], "name": b["name"], "input": map[string]any{}}})
			send("content_block_delta", map[string]any{"index": i, "delta": map[string]any{"type": "input_json_delta", "partial_json": string(input)}})
		} else {
			send("content_block_start", map[string]any{"index": i, "content_block": map[string]any{"type": "text", "text": ""}})
			for j, word := range strings.Fields(b["text"].(string)) {
				if j > 0 {
					word = " " + word
				}
				if strings.Contains(last, "slow") {
					select {
					case <-r.Context().Done():
						return
					case <-time.After(300 * time.Millisecond):
					}
				}
				send("content_block_delta", map[string]any{"index": i, "delta": map[string]any{"type": "text_delta", "text": word}})
			}
		}
		send("content_block_stop", map[string]any{"index": i})
	}
	send("message_delta", map[string]any{"delta": map[string]any{"stop_reason": stop, "stop_sequence": nil}, "usage": map[string]any{"output_tokens": written}})
	send("message_stop", map[string]any{})
}

func contractHarness(t *testing.T) (*harness, *mockAPI) {
	if os.Getenv("VANDRA_CLAUDE_CONTRACT") != "1" {
		t.Skip("set VANDRA_CLAUDE_CONTRACT=1 to run against the real claude command")
	}
	bin, err := exec.LookPath("claude")
	if err != nil {
		t.Skip("claude not installed")
	}
	mock := &mockAPI{}
	srv := httptest.NewServer(mock)
	t.Cleanup(srv.Close)
	home := t.TempDir()
	config := filepath.Join(home, ".claude")
	for k, v := range map[string]string{
		"HOME":                       home,
		"CLAUDE_CONFIG_DIR":          config,
		"ANTHROPIC_BASE_URL":         srv.URL,
		"ANTHROPIC_API_KEY":          "sk-ant-placeholder",
		"ANTHROPIC_MODEL":            "claude-mock",
		"ANTHROPIC_SMALL_FAST_MODEL": "claude-mock",
		"CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC": "1",
		"DISABLE_AUTOUPDATER":                      "1",
		"DISABLE_TELEMETRY":                        "1",
		"DISABLE_ERROR_REPORTING":                  "1",
		"ANTHROPIC_AUTH_TOKEN":                     "",
		"CLAUDE_CODE_OAUTH_TOKEN":                  "",
	} {
		t.Setenv(k, v)
	}
	cwd, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	h := &harness{t: t, agent: &Agent{Command: bin, Projects: filepath.Join(config, "projects"), Engine: filepath.Join(home, "engine")}, ref: app.SessionRef{ID: sid, Cwd: cwd}}
	t.Cleanup(func() {
		h.agent.Close()
		mock.mu.Lock()
		t.Logf("API requests: %q", mock.paths)
		mock.mu.Unlock()
	})
	return h, mock
}

func contractCtx(t *testing.T) context.Context {
	c, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	t.Cleanup(cancel)
	return c
}

func TestContractTextTurn(t *testing.T) {
	h, _ := contractHarness(t)
	got, err := h.turn(contractCtx(t), "P:hello there")
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("emitted %q", got)
	last := got[len(got)-1]
	if !strings.Contains(last, "<") || !strings.HasSuffix(last, "=agent:You said: P:hello there") {
		t.Fatalf("no rekeyed final item: %q", got)
	}
	final := strings.SplitN(last, "<", 2)[0]
	tr := h.transcript()
	t.Logf("transcript %q", tr)
	if len(tr) == 0 || !strings.Contains(strings.Join(tr, "|"), "agent:"+final+":You said: P:hello there") {
		t.Fatalf("transcript lacks the final item %s: %q", final, tr)
	}
	if tr[0] != "user:P:hello there" {
		t.Fatalf("first item %q", tr[0])
	}
	if _, err := h.turn(contractCtx(t), "P:second"); err != nil {
		t.Fatalf("second turn: %v", err)
	}
}

func TestContractCancel(t *testing.T) {
	h, _ := contractHarness(t)
	c, cancel := context.WithCancel(contractCtx(t))
	var once sync.Once
	start := time.Now()
	err := h.agent.Turn(c, h.ref, app.Prompt{Text: "P:slow one two three four five six seven"}, &recorder{h: h, live: func(app.Live) { once.Do(cancel) }})
	if c.Err() == nil || err == nil {
		t.Fatalf("err = %v", err)
	}
	t.Logf("cancelled after %v: %v", time.Since(start), err)
	if _, err := h.turn(contractCtx(t), "P:after"); err != nil {
		t.Fatalf("turn after cancel: %v", err)
	}
}

func TestContractToolAllowed(t *testing.T) {
	h, mock := contractHarness(t)
	h.answer = func(*apppb.Request) app.Answer { return app.Answer{Option: optionAllow} }
	if _, err := h.turn(contractCtx(t), "P:please use a tool"); err != nil {
		t.Fatal(err)
	}
	if len(h.asked) != 1 || h.asked[0].GetPermission().GetTitle() != "touch created-by-mock" {
		t.Fatalf("asked %v", h.asked)
	}
	if _, err := os.Stat(filepath.Join(h.ref.Cwd, "created-by-mock")); err != nil {
		t.Fatalf("allowed command did not run: %v", err)
	}
	mock.mu.Lock()
	defer mock.mu.Unlock()
	t.Logf("tool results %s", mock.tools)
}

func TestContractToolDenied(t *testing.T) {
	h, mock := contractHarness(t)
	h.answer = func(*apppb.Request) app.Answer { return app.Answer{Option: optionDeny, Message: "denied by test"} }
	got, err := h.turn(contractCtx(t), "P:please use a tool")
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("emitted %q", got)
	mock.mu.Lock()
	defer mock.mu.Unlock()
	if len(mock.tools) != 1 || !strings.Contains(string(mock.tools[0]), "denied by test") {
		t.Fatalf("tool results %s", mock.tools)
	}
	if _, err := os.Stat(filepath.Join(h.ref.Cwd, "created-by-mock")); err == nil {
		t.Fatal("denied command ran")
	}
	t.Logf("tool result %s", mock.tools[0])
	t.Logf("transcript %q", h.transcript())
}

func TestContractQuestionsAnswered(t *testing.T) {
	h, mock := contractHarness(t)
	h.answer = func(*apppb.Request) app.Answer {
		return app.Answer{Answers: []*apppb.QuestionAnswer{
			{QuestionId: "0", Text: "MySQL"}, {QuestionId: "1", Choices: []string{"Docs", "Tests"}},
		}}
	}
	if _, err := h.turn(contractCtx(t), "P:please ask a question"); err != nil {
		t.Fatal(err)
	}
	if len(h.asked) != 1 {
		t.Fatalf("asked %v", h.asked)
	}
	q := h.asked[0].GetQuestions().GetQuestions()
	if len(q) != 2 || q[0].GetText() != "Which database?" || q[1].GetChoices()[1].GetLabel() != "Tests" || !q[1].GetMultiple() || !q[0].GetOther() {
		t.Fatalf("questions %v", h.asked[0])
	}
	mock.mu.Lock()
	defer mock.mu.Unlock()
	t.Logf("tool results %s", mock.tools)
	if len(mock.tools) != 1 || !strings.Contains(string(mock.tools[0]), `MySQL`) || !strings.Contains(string(mock.tools[0]), `Docs, Tests`) ||
		strings.Contains(string(mock.tools[0]), `"is_error":true`) {
		t.Fatalf("the model did not get the answers: %s", mock.tools)
	}
}

func TestContractQuestionsDeclined(t *testing.T) {
	h, mock := contractHarness(t)
	h.answer = func(*apppb.Request) app.Answer { return app.Answer{Message: "decide yourself"} }
	if _, err := h.turn(contractCtx(t), "P:please ask a question"); err != nil {
		t.Fatal(err)
	}
	mock.mu.Lock()
	defer mock.mu.Unlock()
	t.Logf("tool results %s", mock.tools)
	if len(mock.tools) != 1 || !strings.Contains(string(mock.tools[0]), "decide yourself") {
		t.Fatalf("tool results %s", mock.tools)
	}
}

// A plan Claude Code wrote in plan mode is shown for approval; approving
// it with edits accepted leaves plan mode for acceptEdits.
func TestContractPlanApproved(t *testing.T) {
	h, mock := contractHarness(t)
	h.ref.Permission = "plan"
	h.answer = func(*apppb.Request) app.Answer { return app.Answer{Option: optionAllowEdits} }
	if _, err := h.turn(contractCtx(t), "P:please exit plan"); err != nil {
		t.Fatal(err)
	}
	if len(h.asked) != 1 || h.asked[0].GetPermission().GetDetail() != "# Plan\n\n1. Make the file.\n" {
		t.Fatalf("asked %v", h.asked)
	}
	if !slices.Equal(h.moved, []string{"acceptEdits"}) {
		t.Fatalf("moved %q", h.moved)
	}
	mock.mu.Lock()
	defer mock.mu.Unlock()
	if last := string(mock.tools[len(mock.tools)-1]); !strings.Contains(last, "approved your plan") {
		t.Fatalf("tool result %s", last)
	}
}

func TestContractPlanSentBack(t *testing.T) {
	h, mock := contractHarness(t)
	h.ref.Permission = "plan"
	h.answer = func(*apppb.Request) app.Answer { return app.Answer{Option: optionDeny, Message: "add tests first"} }
	if _, err := h.turn(contractCtx(t), "P:please exit plan"); err != nil {
		t.Fatal(err)
	}
	if len(h.moved) != 0 {
		t.Fatalf("moved %q", h.moved)
	}
	mock.mu.Lock()
	defer mock.mu.Unlock()
	if last := string(mock.tools[len(mock.tools)-1]); !strings.Contains(last, "add tests first") {
		t.Fatalf("tool result %s", last)
	}
}

func TestContractDenyAndStop(t *testing.T) {
	h, mock := contractHarness(t)
	h.answer = func(*apppb.Request) app.Answer { return app.Answer{Option: optionStop} }
	if _, err := h.turn(contractCtx(t), "P:please use a tool"); !errors.Is(err, app.ErrTurnStopped) {
		t.Fatalf("expected a user stop, got %v", err)
	}
	mock.mu.Lock()
	asked := len(mock.paths)
	mock.mu.Unlock()
	if asked != 1 {
		t.Fatalf("the model was asked %d times", asked)
	}
	if _, err := os.Stat(filepath.Join(h.ref.Cwd, "created-by-mock")); err == nil {
		t.Fatal("denied command ran")
	}
	if _, err := h.turn(contractCtx(t), "P:next"); err != nil {
		t.Fatalf("next turn: %v", err)
	}
}

// Claude Code copies a session under the id Vandra chose, leaves the
// original alone, and lists both in its history.
func TestContractForkAndHistory(t *testing.T) {
	h, _ := contractHarness(t)
	if _, err := h.turn(contractCtx(t), "P: first"); err != nil {
		t.Fatal(err)
	}
	original := h.ref
	original.Native = native(app.SessionRef{ID: sid})
	h.ref = app.SessionRef{ID: otherSid, Cwd: original.Cwd, ForkFrom: original.Native}
	if _, err := h.turn(contractCtx(t), "P: second"); err != nil {
		t.Fatal(err)
	}
	if len(h.bound) != 2 || h.bound[1] != native(app.SessionRef{ID: otherSid}) {
		t.Fatalf("bound %q", h.bound)
	}
	h.ref.Native = h.bound[1]
	fork := strings.Join(h.transcript(), "|")
	if !strings.Contains(fork, "user:P: first") || !strings.Contains(fork, "user:P: second") {
		t.Fatalf("fork %q", fork)
	}
	if orig := strings.Join(h.transcriptOf(original), "|"); strings.Contains(orig, "second") {
		t.Fatalf("original changed: %q", orig)
	}
	past, err := h.agent.History(contractCtx(t), 10)
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]string{}
	for _, p := range past {
		if p.Cwd == original.Cwd {
			found[p.Native] = p.Title
		}
	}
	if _, ok := found[original.Native]; !ok || len(found) != 2 {
		t.Fatalf("history %+v", past)
	}
	t.Logf("history %q", found)
}

func TestContractSymlinkedWorkingDirectory(t *testing.T) {
	h, _ := contractHarness(t)
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(h.ref.Cwd, link); err != nil {
		t.Fatal(err)
	}
	h.ref.Cwd = link
	if _, err := h.turn(contractCtx(t), "P: first"); err != nil {
		t.Fatal(err)
	}
	h.agent.Close()
	h.agent = &Agent{Command: h.agent.Command, Projects: h.agent.Projects, Engine: h.agent.Engine}
	if _, err := h.turn(contractCtx(t), "P: second"); err != nil {
		t.Fatal(err)
	}
	if tr := strings.Join(h.transcript(), "|"); !strings.Contains(tr, "user:P: first") || !strings.Contains(tr, "user:P: second") {
		t.Fatalf("transcript %q", tr)
	}
}

// Settings that would run Claude Code without asking do not apply: a
// session runs at its own level, which can be raised within a turn.
func TestContractPermissionLevels(t *testing.T) {
	h, _ := contractHarness(t)
	config := os.Getenv("CLAUDE_CONFIG_DIR")
	if err := os.MkdirAll(config, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(config, "settings.json"), []byte(`{"permissions":{"defaultMode":"bypassPermissions"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	h.answer = func(*apppb.Request) app.Answer { return app.Answer{Option: optionDeny} }
	if _, err := h.turn(contractCtx(t), "P:use a tool"); err != nil {
		t.Fatal(err)
	}
	made := filepath.Join(h.ref.Cwd, "created-by-mock")
	if _, err := os.Stat(made); len(h.asked) != 1 || err == nil {
		t.Fatalf("asked %d times, file made: %v", len(h.asked), err == nil)
	}

	// Raised to full access while a turn runs.
	c, cancel := context.WithCancel(contractCtx(t))
	defer cancel()
	errc := make(chan error, 1)
	go func() { _, err := h.turn(c, "P:slow reply"); errc <- err }()
	full := h.ref
	full.Permission = "bypassPermissions"
	for {
		err := h.agent.SetPermission(contractCtx(t), full)
		if err == nil {
			break
		}
		if !errors.Is(err, errNoTurn) {
			t.Fatal(err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := <-errc; err != nil {
		t.Fatal(err)
	}
	h.ref = full
	if _, err := h.turn(contractCtx(t), "P:use a tool again"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(made); len(h.asked) != 1 || err != nil {
		t.Fatalf("asked %d times, file made: %v", len(h.asked), err == nil)
	}
	if len(h.moved) != 0 || h.applied != 3 {
		t.Fatalf("moved %q, applied %d", h.moved, h.applied)
	}
}

// Where the user stopped Claude Code and what it compacted to show as such,
// not as things the user said; the compaction shows once.
func TestContractInterruptionAndCompaction(t *testing.T) {
	h, _ := contractHarness(t)
	if _, err := h.turn(contractCtx(t), "P:hello"); err != nil {
		t.Fatal(err)
	}
	c, cancel := context.WithCancel(contractCtx(t))
	var once sync.Once
	if err := h.agent.Turn(c, h.ref, app.Prompt{Text: "P:slow one two three four five six"}, &recorder{h: h, live: func(app.Live) { once.Do(cancel) }}); c.Err() == nil {
		t.Fatalf("not cancelled: %v", err)
	}
	if _, err := h.turn(contractCtx(t), "/compact"); err != nil {
		t.Fatal(err)
	}
	tr := strings.Join(h.transcript(), "\n")
	t.Logf("transcript:\n%s", tr)
	for _, re := range []string{
		`(?m)^interrupted:[^:]+:$`,
		`(?m)^compaction:[^:]+:The user said P:slow one two three four five six$`,
	} {
		if !regexp.MustCompile(re).MatchString(tr) {
			t.Errorf("transcript lacks %s", re)
		}
	}
	for _, leak := range []string{"user:[Request interrupted", "<command-name>", "<local-command", "user:/compact", "Compacted"} {
		if strings.Contains(tr, leak) {
			t.Errorf("transcript shows %q", leak)
		}
	}
}

// Claude Code retries a reply cut short or refused, then gives up with a
// message of its own, which shows as a failure notice rather than as the
// model's words.
func TestContractTokenLimitAndRefusal(t *testing.T) {
	h, _ := contractHarness(t)
	for prompt, want := range map[string]string{
		"P:cut short": "exceeded the 32000 output token maximum",
		"P:refuse":    "safeguards flagged this message",
	} {
		got, err := h.turn(contractCtx(t), prompt)
		if err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "(success)") {
			t.Errorf("%s: err %v", prompt, err)
		}
		if last := got[len(got)-1]; !strings.Contains(last, "=notice:true:API Error: ") {
			t.Errorf("%s: last live item %q", prompt, last)
		}
	}
	tr := strings.Join(h.transcript(), "\n")
	t.Logf("transcript:\n%s", tr)
	for _, re := range []string{
		`(?m)^notice:[^:]+:true:API Error: Claude's response exceeded`,
		`(?m)^notice:[^:]+:false:claude-mock's safeguards stopped the response above`,
		`(?m)^notice:[^:]+:true:API Error: claude-mock's safeguards flagged`,
	} {
		if !regexp.MustCompile(re).MatchString(tr) {
			t.Errorf("transcript lacks %s", re)
		}
	}
	if regexp.MustCompile(`(?m)^agent:[^:]+:API Error`).MatchString(tr) {
		t.Error("Claude Code's own message shows as the agent's")
	}
}

// After /clear Claude Code carries on in a new session, which the session
// follows: its transcript is the new file, and a restart resumes it.
func TestContractClearMovesToANewSession(t *testing.T) {
	h, _ := contractHarness(t)
	if _, err := h.turn(contractCtx(t), "P:before"); err != nil {
		t.Fatal(err)
	}
	h.ref.Native = h.bound[0]
	if _, err := h.turn(contractCtx(t), "/clear"); err != nil {
		t.Fatal(err)
	}
	if len(h.bound) != 2 || h.bound[1] == h.bound[0] {
		t.Fatalf("bound %q", h.bound)
	}
	h.ref.Native = h.bound[1]
	if _, err := h.turn(contractCtx(t), "P:after clear"); err != nil {
		t.Fatal(err)
	}
	h.agent.Close()
	h.agent = &Agent{Command: h.agent.Command, Projects: h.agent.Projects, Engine: h.agent.Engine}
	t.Cleanup(h.agent.Close)
	if _, err := h.turn(contractCtx(t), "P:after restart"); err != nil {
		t.Fatal(err)
	}
	tr := strings.Join(h.transcript(), "\n")
	t.Logf("transcript:\n%s", tr)
	if !strings.Contains(tr, "user:P:after clear") || !strings.Contains(tr, "user:P:after restart") || strings.Contains(tr, "P:before") {
		t.Fatalf("transcript of the new session:\n%s", tr)
	}
	if len(h.bound) != 2 {
		t.Fatalf("bound %q", h.bound)
	}
}

func TestContractModelAndEffort(t *testing.T) {
	h, mock := contractHarness(t)
	models, err := h.agent.Models(contractCtx(t))
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, m := range models {
		ids = append(ids, m.GetId())
	}
	t.Logf("models %q, the default standing for %q", ids, models[0].GetStandsFor())
	// Listed as Claude Code's picker names them, each with the model it
	// resolves to.
	i := slices.Index(ids, "haiku")
	if !slices.Contains(ids, "") || i < 0 || !strings.HasPrefix(models[i].GetResolved(), "claude-haiku-") {
		t.Fatalf("models %q lack the default or haiku as resolved", ids)
	}
	if models[0].GetId() != "" || models[0].GetStandsFor() == "" {
		t.Fatalf("the default %v says not what it stands for", models[0])
	}
	// Each has the effort it runs at unless one is chosen, as Claude Code
	// applies it: the models' own differ.
	defaults := map[string]string{}
	for _, m := range models {
		defaults[m.GetId()] = m.GetDefaultEffort()
	}
	if defaults["opus"] != "medium" || defaults["fable"] != "high" {
		t.Fatalf("default efforts %q", defaults)
	}
	asked := func() string {
		mock.mu.Lock()
		defer mock.mu.Unlock()
		a := mock.asked[len(mock.asked)-1]
		mock.asked = nil
		return a
	}

	h.ref.Model, h.ref.Effort = "haiku", "low"
	if _, err := h.turn(contractCtx(t), "P:one"); err != nil {
		t.Fatal(err)
	}
	if got := asked(); got != models[i].GetResolved()+"/low" {
		t.Fatalf("first turn asked %s", got)
	}
	proc := func() *process {
		h.agent.mu.Lock()
		defer h.agent.mu.Unlock()
		return h.agent.procs[h.ref.ID].proc
	}
	first := proc()
	// A change starts Claude Code again, resuming the session.
	h.ref.Model, h.ref.Effort = "", "high"
	if _, err := h.turn(contractCtx(t), "P:two"); err != nil {
		t.Fatal(err)
	}
	if got := asked(); strings.HasPrefix(got, "claude-haiku") || !strings.HasSuffix(got, "/high") {
		t.Fatalf("second turn asked %s", got)
	}
	if proc() == first || first.alive() {
		t.Fatal("the process started with the old model still runs")
	}
}

func TestContractProviderEndpointWinsOverTheUsers(t *testing.T) {
	h, own := contractHarness(t)
	// The user's settings name another key; the environment has one too.
	config := os.Getenv("CLAUDE_CONFIG_DIR")
	if err := os.MkdirAll(config, 0o700); err != nil {
		t.Fatal(err)
	}
	user := `{"env": {"ANTHROPIC_AUTH_TOKEN": "user-token"}, "apiKeyHelper": "echo user-helper"}`
	if err := os.WriteFile(filepath.Join(config, "settings.json"), []byte(user), 0o600); err != nil {
		t.Fatal(err)
	}
	relay := &mockAPI{}
	srv := httptest.NewServer(relay)
	t.Cleanup(srv.Close)
	dir := filepath.Join(t.TempDir(), "it's here")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "p")
	if err := os.WriteFile(file, []byte("sk-relay-key"), 0o600); err != nil {
		t.Fatal(err)
	}
	h.ref.Provider = &app.Provider{ID: "p", Kind: apppb.ProviderKind_PROVIDER_KIND_ENDPOINT, BaseURL: srv.URL, SecretFile: file}
	if _, err := h.turn(contractCtx(t), "P:hello relay"); err != nil {
		t.Fatal(err)
	}
	relay.mu.Lock()
	keys := slices.Clone(relay.keys)
	relay.mu.Unlock()
	own.mu.Lock()
	ownKeys := slices.Clone(own.keys)
	own.mu.Unlock()
	t.Logf("relay %q, own %q", keys, ownKeys)
	if len(keys) == 0 || len(ownKeys) != 0 {
		t.Fatalf("requests: relay %d, own endpoint %d", len(keys), len(ownKeys))
	}
	for _, k := range keys {
		if !strings.Contains(k, "sk-relay-key") || strings.Contains(k, "user") || strings.Contains(k, "placeholder") {
			t.Fatalf("signed in with %q", k)
		}
	}
}

func TestContractImagesAndFilesReachTheModel(t *testing.T) {
	h, mock := contractHarness(t)
	files := t.TempDir()
	h.agent.Files = files
	var png bytes.Buffer
	if err := pngenc.Encode(&png, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	shot, notes := filepath.Join(files, "shot.png"), filepath.Join(files, "notes.txt")
	_ = os.WriteFile(shot, png.Bytes(), 0o600)
	_ = os.WriteFile(notes, []byte("plant pears"), 0o600)
	r := &recorder{h: h}
	p := app.Prompt{Text: "P:look", Files: []app.File{
		{Name: "shot.png", MediaType: "image/png", Size: int64(png.Len()), Path: shot},
		{Name: "notes.txt", MediaType: "text/plain; charset=utf-8", Size: 11, Path: notes},
	}}
	if err := h.agent.Turn(contractCtx(t), h.ref, p, r); err != nil {
		t.Fatal(err)
	}
	mock.mu.Lock()
	images := slices.Clone(mock.images)
	mock.mu.Unlock()
	if !slices.Equal(images, []string{"image/png"}) {
		t.Fatalf("the model got images %q", images)
	}
	want := "user:P:look\n\n[Attached: " + notes + `][image "\x89PNG`
	if tr := strings.Join(h.transcript(), "|"); !strings.Contains(tr, want) {
		t.Fatalf("transcript lacks %q: %s", want, tr)
	}
}

func TestContractImagesSitInTheTextAsSent(t *testing.T) {
	h, mock := contractHarness(t)
	var png bytes.Buffer
	if err := pngenc.Encode(&png, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	shot := filepath.Join(t.TempDir(), "shot.png")
	_ = os.WriteFile(shot, png.Bytes(), 0o600)
	text := "P:compare this with that"
	p := app.Prompt{Text: text, Files: []app.File{
		{Name: "a.png", MediaType: "image/png", Size: int64(png.Len()), Path: shot, At: len("P:compare this")},
		{Name: "b.png", MediaType: "image/png", Size: int64(png.Len()), Path: shot, At: len(text)},
	}}
	if err := h.agent.Turn(contractCtx(t), h.ref, p, &recorder{h: h}); err != nil {
		t.Fatal(err)
	}
	mock.mu.Lock()
	got := slices.Clone(mock.prompt)
	mock.mu.Unlock()
	// Claude Code adds blocks of its own around the user's.
	if i := slices.Index(got, "P:compare this"); i >= 0 {
		got = got[i:min(i+4, len(got))]
	}
	if want := []string{"P:compare this", "<image>", " with that", "<image>"}; !slices.Equal(got, want) {
		t.Fatalf("the model got %q, want %q", got, want)
	}
	// Read back, each where it was put.
	var at []uint32
	data, err := os.ReadFile(h.agent.TranscriptPath(h.ref))
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range bytes.Split(data, []byte("\n")) {
		items, _ := h.agent.Project(line)
		for _, it := range items {
			if u := it.GetUser(); u.GetText() == text {
				for _, im := range u.GetImages() {
					at = append(at, im.GetAt())
				}
			}
		}
	}
	if !slices.Equal(at, []uint32{uint32(len("P:compare this")), uint32(len(text))}) {
		t.Fatalf("read back at %v", at)
	}
}

func TestContractSubagentsShowWhatTheyDid(t *testing.T) {
	h, _ := contractHarness(t)
	if _, err := h.turn(contractCtx(t), "P:delegate"); err != nil {
		t.Fatal(err)
	}
	var call string
	for _, l := range h.transcript() {
		if strings.Contains(l, ":Agent:") {
			call = strings.Split(l, ":")[2]
		}
	}
	if call == "" {
		t.Fatalf("no subagent call in %q", h.transcript())
	}
	// It may finish after the turn: wait for its reply.
	deadline := time.Now().Add(10 * time.Second)
	for {
		items, ok, err := h.agent.Subagent(contractCtx(t), h.ref, call)
		if err != nil {
			t.Fatal(err)
		}
		got := render(items)
		if ok && strings.Contains(got, "agent:") {
			if !strings.Contains(got, "user:") || !strings.Contains(got, "P:sub look around") || !strings.Contains(got, "You said: P:sub look around") {
				t.Fatalf("subagent items %s", got)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("subagent items %s, %v", got, ok)
		}
		time.Sleep(100 * time.Millisecond)
	}
	if _, ok, _ := h.agent.Subagent(contractCtx(t), h.ref, "toolu_none"); ok {
		t.Fatal("a call that started no subagent has one")
	}
}

func TestContractPlansBecomePlanItems(t *testing.T) {
	// Claude Code offers the task tools at an endpoint of its own choosing
	// only when told to, and TodoWrite when the task tools are off.
	for _, tc := range []struct {
		name, env, value string
		want             []string
	}{
		{"tasks", "CLAUDE_CODE_ENABLE_TODO_TOOLS", "true", []string{"plan:false:1=Write the tests/PENDING", "plan:false:1=/IN_PROGRESS"}},
		{"todos", "CLAUDE_CODE_ENABLE_TASKS", "false", []string{
			"plan:true:=Write the tests/PENDING,=Fix the parser/PENDING",
			"plan:true:=Write the tests/IN_PROGRESS,=Fix the parser/PENDING",
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(tc.env, tc.value)
			h, _ := contractHarness(t)
			live, err := h.turn(contractCtx(t), "P:keep a plan")
			if err != nil {
				t.Fatal(err)
			}
			var plans []string
			for _, l := range h.transcript() {
				kind, rest, _ := strings.Cut(l, ":")
				if kind == "plan" {
					_, text, _ := strings.Cut(rest, ":")
					plans = append(plans, "plan:"+text)
				}
				if strings.Contains(l, ":TaskCreate:") || strings.Contains(l, ":TodoWrite:") || strings.Contains(l, ":TaskUpdate:") {
					t.Errorf("plan tool shown as a call: %s", l)
				}
			}
			if !slices.Equal(plans, tc.want) {
				t.Fatalf("plans %q, want %q; transcript %q", plans, tc.want, h.transcript())
			}
			var livePlans int
			for _, l := range live {
				if strings.Contains(l, "=plan:") {
					livePlans++
				}
			}
			if livePlans != len(tc.want) {
				t.Fatalf("%d plans live, want %d: %q", livePlans, len(tc.want), live)
			}
		})
	}
}

// An engine asked for Claude Code's own "opus" or "opus[1m]" runs it as
// this Claude Code means it: its Opus, by the API's name for it, with the
// long context as it asks for that model, a beta or none for one that has
// it natively. The alias's meaning is the lender's.
func TestContractEngineRunsTheAliasAsItMeansIt(t *testing.T) {
	h, mock := contractHarness(t)
	for _, model := range []string{"opus", "opus[1m]"} {
		mock.mu.Lock()
		mock.asked, mock.betas = nil, nil
		mock.mu.Unlock()
		turn := &apppb.BridgeTurn{Model: model, Items: []*apppb.BridgeItem{user("P:" + model)}}
		if err := h.agent.Serve(contractCtx(t), app.BridgeCaller{Node: "node-a", Session: "session-" + strings.Trim(model, "[]")}, nil, turn, func(*apppb.BridgeEvent) error { return nil }); err != nil {
			t.Fatal(err)
		}
		mock.mu.Lock()
		asked, betas := slices.Clone(mock.asked), slices.Clone(mock.betas)
		mock.mu.Unlock()
		t.Logf("%s: asked %q with betas %q", model, asked, betas)
		if !slices.ContainsFunc(asked, func(a string) bool { return strings.HasPrefix(a, "claude-opus-") }) || slices.ContainsFunc(asked, func(a string) bool { return strings.Contains(a, "[1m]") }) {
			t.Fatalf("%s: asked %q", model, asked)
		}
	}
}

// A bridged session's Claude Code sends the model as picked, "opus" as
// "opus" and "opus[1m]" as "opus" with the long-context beta, at its
// effort, for the engine answering to say which model that is.
func TestContractABridgedSessionSendsTheModelAsPicked(t *testing.T) {
	h, _ := contractHarness(t)
	bridge := &mockAPI{}
	srv := httptest.NewServer(bridge)
	t.Cleanup(srv.Close)
	key := filepath.Join(t.TempDir(), "key")
	if err := os.WriteFile(key, []byte("vs-session-key"), 0o600); err != nil {
		t.Fatal(err)
	}
	h.ref.Provider = &app.Provider{ID: "bridge", Kind: apppb.ProviderKind_PROVIDER_KIND_ENDPOINT, BaseURL: srv.URL, SecretFile: key, Bridged: true}
	for _, c := range []struct {
		model string
		long  bool
	}{{"opus", false}, {"opus[1m]", true}} {
		bridge.mu.Lock()
		bridge.asked, bridge.betas = nil, nil
		bridge.mu.Unlock()
		h.ref.Model, h.ref.Effort = c.model, "high"
		if _, err := h.turn(contractCtx(t), "P:"+c.model); err != nil {
			t.Fatal(err)
		}
		bridge.mu.Lock()
		asked, betas := slices.Clone(bridge.asked), slices.Clone(bridge.betas)
		bridge.mu.Unlock()
		t.Logf("%s: asked %q with betas %q", c.model, asked, betas)
		i := slices.Index(asked, "opus/high")
		if i < 0 || slices.ContainsFunc(asked, func(a string) bool { return strings.HasPrefix(a, "claude-") }) {
			t.Fatalf("%s: asked %q", c.model, asked)
		}
		if long := i < len(betas) && slices.Contains(strings.Split(betas[i], ","), bridgewire.LongContextBeta); long != c.long {
			t.Fatalf("%s: betas %q", c.model, betas)
		}
	}
}

// A bridged session asks for the bound Claude Code assumes for a name it
// does not know, and takes a longer answer the engine ended as one: it
// stays one request, its text whole.
func TestContractABridgedSessionTakesAnAnswerPastItsBound(t *testing.T) {
	h, _ := contractHarness(t)
	bridge := &mockAPI{}
	srv := httptest.NewServer(bridge)
	t.Cleanup(srv.Close)
	key := filepath.Join(t.TempDir(), "key")
	if err := os.WriteFile(key, []byte("vs-session-key"), 0o600); err != nil {
		t.Fatal(err)
	}
	h.ref.Provider = &app.Provider{ID: "bridge", Kind: apppb.ProviderKind_PROVIDER_KIND_ENDPOINT, BaseURL: srv.URL, SecretFile: key, Bridged: true}
	h.ref.Model = "opus"
	events, err := h.turn(contractCtx(t), "P:write long")
	if err != nil {
		t.Fatal(err)
	}
	bridge.mu.Lock()
	bounds := slices.Clone(bridge.bounds)
	bridge.mu.Unlock()
	long := slices.ContainsFunc(events, func(e string) bool { return strings.Contains(e, strings.Repeat("x", 200_000)) })
	t.Logf("bounds %v, whole answer %v, %d events", bounds, long, len(events))
	if len(bounds) != 1 || !long {
		t.Fatalf("bounds %v, whole answer %v", bounds, long)
	}
}

// An engine answers within its own Claude Code's bound for the model, not
// the 32k a requester's Claude Code assumes for a name it does not know:
// a long answer comes back whole, ended, in one request.
func TestContractEngineAnswersWithinItsOwnBound(t *testing.T) {
	h, mock := contractHarness(t)
	turn := &apppb.BridgeTurn{Model: "opus", MaxTokens: 32_000, Items: []*apppb.BridgeItem{user("P:write long")}}
	var text string
	var stop apppb.BridgeStopReason
	if err := h.agent.Serve(contractCtx(t), app.BridgeCaller{Node: "node-a", Session: "session-long"}, nil, turn, func(e *apppb.BridgeEvent) error {
		switch k := e.GetKind().(type) {
		case *apppb.BridgeEvent_Text:
			text += k.Text
		case *apppb.BridgeEvent_Stop:
			stop = k.Stop.GetReason()
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	mock.mu.Lock()
	bounds := slices.Clone(mock.bounds)
	mock.mu.Unlock()
	t.Logf("engine bounds %v, stop %v, %d characters", bounds, stop, len(text))
	if len(bounds) != 1 || bounds[0] <= 32_000 || stop != apppb.BridgeStopReason_BRIDGE_STOP_REASON_END || !strings.Contains(text, strings.Repeat("x", 200_000)) {
		t.Fatalf("bounds %v, stop %v, %d characters", bounds, stop, len(text))
	}
}
