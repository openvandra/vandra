package claude

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
)

// fakeEngineEnv makes the test binary a Claude Code serving bridged turns:
// a prompt saying "use the tool" calls the requester's echo tool and then says what
// it returned; any other says how many messages it was given, so that a
// warm run is told apart from a new one.
const fakeEngineEnv = "VANDRA_FAKE_ENGINE"

func fakeEngine() {
	if base := os.Getenv("SYNTHETIC_ENGINE_ROOT"); base != "" {
		checkQuietChild()
		cwd, _ := os.Getwd()
		if !strings.HasPrefix(cwd, base+string(filepath.Separator)) || os.TempDir() != cwd {
			os.Exit(23)
		}
	}
	in := bufio.NewScanner(os.Stdin)
	in.Buffer(nil, 16<<20)
	out := bufio.NewWriter(os.Stdout)
	emit := func(v any) {
		b, _ := json.Marshal(v)
		_, _ = out.Write(append(b, '\n'))
		_ = out.Flush()
	}
	event := func(e map[string]any) { emit(map[string]any{"type": "stream_event", "event": e}) }
	said := ""
	say := func(text, stop string, tool string) {
		said = fmt.Sprintf("msg_%d", time.Now().UnixNano())
		event(map[string]any{"type": "message_start", "message": map[string]any{"id": said, "model": "claude-fake", "usage": map[string]any{"input_tokens": 3}}})
		if text != "" {
			event(map[string]any{"type": "content_block_start", "index": 0, "content_block": map[string]any{"type": "text", "text": ""}})
			event(map[string]any{"type": "content_block_delta", "index": 0, "delta": map[string]any{"type": "text_delta", "text": text}})
			event(map[string]any{"type": "content_block_stop", "index": 0})
		}
		if tool != "" {
			event(map[string]any{"type": "content_block_start", "index": 1, "content_block": map[string]any{"type": "tool_use", "id": tool, "name": "echo"}})
			event(map[string]any{"type": "content_block_delta", "index": 1, "delta": map[string]any{"type": "input_json_delta", "partial_json": `{"say":`}})
			event(map[string]any{"type": "content_block_delta", "index": 1, "delta": map[string]any{"type": "input_json_delta", "partial_json": `"hi"}`}})
			event(map[string]any{"type": "content_block_stop", "index": 1})
		}
		event(map[string]any{"type": "message_delta", "delta": map[string]any{"stop_reason": stop}, "usage": map[string]any{"output_tokens": 5}})
		event(map[string]any{"type": "message_stop"})
	}
	// Like Claude Code, it keeps its session's transcript under projects,
	// in the folder of its working directory, and resumes from it.
	session, resume, seed := "", false, ""
	for i, arg := range os.Args[:len(os.Args)-1] {
		if arg == "--session-id" || arg == "--resume" {
			session, resume = os.Args[i+1], arg == "--resume"
		}
		if arg == "--resume" && slices.Contains(os.Args, "--fork-session") {
			seed = os.Args[i+1]
		}
	}
	cwd, _ := os.Getwd()
	projects := os.Getenv(fakeProjectsEnv)
	if !resume && seed == "" {
		projects = filepath.Join(os.Getenv("CLAUDE_CONFIG_DIR"), "projects")
	}
	transcript := filepath.Join(projects, projectFolder(cwd), session+".jsonl")
	_ = os.MkdirAll(filepath.Dir(transcript), 0o700)
	if seed != "" {
		// A fork copies the seed's entries into the session, as its own:
		// they keep the folder they name.
		b, err := os.ReadFile(seed)
		if err != nil {
			os.Exit(3)
		}
		var copied []byte
		for l := range bytes.Lines(b) {
			var entry map[string]any
			_ = json.Unmarshal(l, &entry)
			entry["sessionId"] = session
			c, _ := json.Marshal(entry)
			copied = append(append(copied, c...), '\n')
		}
		_ = os.WriteFile(transcript, copied, 0o600)
		resume = true
	}
	// What the model reads, as Claude Code builds it from its transcript:
	// each request to the model is logged whole, for tests to compare.
	var history []string
	messages, calls := 0, 0
	pendingTool := false
	var steered []string
	// Its entries are as Claude Code writes them, of the fields a record
	// given back is taken with: each message's text in one text block.
	type text struct {
		Type string `json:"type"`
		Text string `json:"text"`
		ID   string `json:"id,omitempty"`
	}
	type message struct {
		ID      string `json:"id,omitempty"`
		Role    string `json:"role"`
		Type    string `json:"type,omitempty"`
		Content []text `json:"content"`
	}
	type line struct {
		Type        string  `json:"type"`
		UUID        string  `json:"uuid"`
		Parent      *string `json:"parentUuid"`
		IsSidechain bool    `json:"isSidechain"`
		Virtual     bool    `json:"isVirtual"`
		SessionID   string  `json:"sessionId"`
		Cwd         string  `json:"cwd"`
		Message     message `json:"message"`
		Block       *int    `json:"apiBlockIndex,omitempty"`
	}
	var parent *string
	if resume {
		b, _ := os.ReadFile(transcript)
		for l := range strings.Lines(string(b)) {
			var m line
			_ = json.Unmarshal([]byte(l), &m)
			if m.Virtual || len(m.Message.Content) == 0 {
				// Not a message: an attachment of a seed's.
				parent = &m.UUID
				continue
			}
			said := m.Message.Content[0].Text
			history = append(history, said)
			if strings.HasPrefix(said, "user: ") {
				messages++
			}
			parent = &m.UUID
		}
	}
	var toolID string
	record := func(m string) {
		history = append(history, m)
		l := line{Type: "user", UUID: newID(), Parent: parent, SessionID: session, Cwd: cwd, Message: message{Role: "user", Content: []text{{Type: "text", Text: m}}}}
		if strings.HasPrefix(m, "assistant: ") {
			// As Claude Code writes a message's block, the last here.
			block := 1
			l.Type, l.Message, l.Block = "assistant", message{ID: said, Role: "assistant", Type: "message", Content: l.Message.Content}, &block
		}
		if toolID != "" {
			l.Message.Content = append(l.Message.Content, text{Type: "tool_use", ID: toolID})
		}
		parent = &l.UUID
		if t, err := os.OpenFile(transcript, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
			b, _ := json.Marshal(l)
			_, _ = t.Write(append(b, '\n'))
			_ = t.Close()
		}
	}
	ask := func() {
		if log := os.Getenv(fakeRequestsEnv); log != "" {
			if f, err := os.OpenFile(log, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
				b, _ := json.Marshal(history)
				_, _ = f.Write(append(b, '\n'))
				_ = f.Close()
			}
		}
	}
	answer := func(text, stop, tool string) {
		ask()
		say(text, stop, tool)
		toolID = tool
		record("assistant: " + text + " " + tool)
		toolID = ""
		emit(map[string]any{"type": "assistant", "uuid": *parent})
	}
	for in.Scan() {
		var f struct {
			Type      string `json:"type"`
			RequestID string `json:"request_id"`
			Response  struct {
				Response struct {
					MCP struct {
						Result struct {
							Content []struct {
								Text string `json:"text"`
							} `json:"content"`
						} `json:"result"`
					} `json:"mcp_response"`
				} `json:"response"`
			} `json:"response"`
			Message struct {
				Content []struct {
					Text string `json:"text"`
				} `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(in.Bytes(), &f) != nil {
			continue
		}
		switch f.Type {
		case "control_request":
			if gate := os.Getenv("FAKE_INIT_GATE"); gate != "" {
				conn, err := net.Dial("tcp", gate)
				if err != nil {
					return
				}
				defer func() { _ = conn.Close() }()
				var signal [1]byte
				if _, err := conn.Read(signal[:]); err != nil || signal[0] != 1 {
					return
				}
			}
			emit(map[string]any{"type": "control_response", "response": map[string]any{"subtype": "success", "request_id": f.RequestID, "response": map[string]any{}}})
		case "control_response":
			// The requester's result: say it and end the turn.
			pendingTool = false
			text := ""
			if c := f.Response.Response.MCP.Result.Content; len(c) != 0 {
				text = c[0].Text
			}
			record("result: " + text)
			reply := "got " + text
			if len(steered) != 0 {
				reply += " | steer: " + strings.Join(steered, "; ")
				steered = nil
			}
			answer(reply, "end_turn", "")
			emit(map[string]any{"type": "result", "subtype": "success", "modelUsage": map[string]any{"claude-fake": map[string]any{"contextWindow": fakeWindow}}})
		case "user":
			messages++
			var text string
			for _, c := range f.Message.Content {
				text += c.Text
			}
			if !resume && text == "." {
				// The disconnected opening probe stops before the model request.
				data := `{"type":"user"}
{"type":"attachment","attachment":{"type":"environment","snapshot":{"workingDirectory":"private","isWorktree":false,"isGitRepo":false,"additionalWorkingDirectories":[],"platform":"synthetic-host","shell":"sh","osVersion":"synthetic"}}}
{"type":"api-request"}
`
				if trace := os.Getenv("FAKE_PROBE_TRACE"); trace != "" {
					f, _ := os.OpenFile(trace, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
					_, _ = f.WriteString(".")
					_ = f.Close()
				}
				switch os.Getenv("FAKE_PROBE_MODE") {
				case "exit":
					return
				case "slow":
					time.Sleep(150 * time.Millisecond)
				case "invalid":
					data = `{"type":"api-request"}`
				case "private":
					data = strings.Replace(data, `{"type":"api-request"}`, `{"type":"attachment","attachment":{"type":"extra","path":"`+filepath.Dir(filepath.Dir(cwd))+`/private"}}
{"type":"api-request"}`, 1)
				case "login":
					if os.Getenv("CLAUDE_CONFIG_DIR") == os.Getenv("FAKE_LOGIN_CONFIG") {
						data = `{"type":"api-request"}`
					}
					for _, k := range []string{"CLAUDE_CODE_OAUTH_TOKEN", "http_proxy", "https_proxy", "no_proxy", "all_proxy", "ANTHROPIC_VERTEX_BASE_URL", "ANTHROPIC_FOUNDRY_BASE_URL"} {
						if strings.HasPrefix(os.Getenv(k), "synthetic-") {
							data = `{"type":"api-request"}`
						}
					}
				}
				_ = os.WriteFile(transcript, []byte(data), 0o600)
				continue
			}
			if os.Getenv("FAKE_PROBE_MODE") == "login" && os.Getenv("CLAUDE_CONFIG_DIR") == os.Getenv("FAKE_LOGIN_CONFIG") &&
				os.Getenv("CLAUDE_CODE_OAUTH_TOKEN") == "synthetic-login" && os.Getenv("https_proxy") == "synthetic-route" {
				emit(map[string]any{"type": "result", "subtype": "success", "is_error": true, "result": "API Error: 401 authentication_error"})
				continue
			}
			if pendingTool {
				record("steer: " + text)
				steered = append(steered, text)
				continue
			}
			record("user: " + text)
			if strings.Contains(text, "use the tool") {
				calls++
				pendingTool = true
				id := fmt.Sprintf("toolu_%d_%d", messages, calls)
				answer("calling", "tool_use", id)
				emit(map[string]any{"type": "control_request", "request_id": "mcp" + id, "request": map[string]any{
					"subtype": "mcp_message", "server_name": "vandra", "message": map[string]any{
						"jsonrpc": "2.0", "id": calls, "method": "tools/call",
						"params": map[string]any{"name": "echo", "arguments": map[string]any{"say": "hi"}, "_meta": map[string]any{"claudecode/toolUseId": id}},
					},
				}})
				continue
			}
			if strings.Contains(text, "unfinished tasks") {
				// A record whose background tasks never finished, as
				// Claude Code resumes it: a turn of its own for their
				// notices, closed before this message's.
				emit(map[string]any{"type": "system", "subtype": "task_notification", "task_id": "synthetic", "status": "stopped"})
				emit(map[string]any{"type": "result", "subtype": "success", "is_error": false, "result": "", "num_turns": 0})
			}
			if strings.Contains(text, "unreachable") && !strings.Contains(text, "reachable again") {
				// A model Claude Code cannot reach: it retries, and says
				// nothing of it but that.
				emit(map[string]any{"type": "system", "subtype": "api_retry", "attempt": 1, "max_retries": 10, "error": "unknown"})
				continue
			}
			if strings.Contains(text, "drop the stream") {
				// The model's stream lost after some reasoning, as Claude
				// Code ends its turn on it with retries spent.
				event(map[string]any{"type": "message_start", "message": map[string]any{"id": "msg_cut", "model": "claude-fake"}})
				event(map[string]any{"type": "content_block_start", "index": 0, "content_block": map[string]any{"type": "thinking", "thinking": ""}})
				event(map[string]any{"type": "content_block_delta", "index": 0, "delta": map[string]any{"type": "thinking_delta", "thinking": "partial"}})
				emit(map[string]any{"type": "result", "subtype": "success", "is_error": true, "result": "API Error: Connection lost before a response was produced."})
				continue
			}
			if strings.Contains(text, "over the plan") {
				// A usage limit, as Claude Code may end a turn on one:
				// without the model's stop, and not marked an error.
				emit(map[string]any{"type": "result", "subtype": "success", "is_error": false, "result": "You've hit your 5-hour limit · resets 5:30pm"})
				continue
			}
			if strings.Contains(text, "overloaded") {
				// The API overloaded past Claude Code's retries, its error's
				// body quoted as Claude Code does.
				emit(map[string]any{"type": "result", "subtype": "success", "is_error": true,
					"result": `API Error: 529 {"type":"error","error":{"type":"overloaded_error","message":"Overloaded"}}`})
				continue
			}
			if strings.Contains(text, "too long") {
				// The API's refusal of a prompt over the window, as
				// Claude Code reports it.
				emit(map[string]any{"type": "result", "subtype": "success", "is_error": true, "result": "API Error: 400 Prompt is too long: 1234 tokens > 1000 maximum"})
				continue
			}
			limits := func() {
				var info any
				_ = json.Unmarshal([]byte(limitEvent), &info)
				emit(map[string]any{"type": "rate_limit_event", "rate_limit_info": info})
			}
			// "late" says the limits after the model stopped, before the
			// turn closes, as Claude Code may.
			near, late := strings.Contains(text, "near the limit"), strings.Contains(text, "late")
			if near && !late {
				limits()
			}
			answer(fmt.Sprintf("message %d", messages), "end_turn", "")
			if near && late {
				limits()
			}
			emit(map[string]any{"type": "result", "subtype": "success", "modelUsage": map[string]any{"claude-fake": map[string]any{"contextWindow": fakeWindow}}})
		}
	}
}

// fakeWindow is the context window the fake says its model has.
const fakeWindow = 1000

// fakeProjectsEnv tells the fake Claude Code where its projects are;
// fakeRequestsEnv, if set, the file it logs what its model reads to.
const (
	fakeProjectsEnv = "VANDRA_FAKE_PROJECTS"
	fakeRequestsEnv = "VANDRA_FAKE_REQUESTS"
)

func newEngine(t *testing.T) *Agent {
	t.Helper()
	t.Setenv(fakeEngineEnv, "1")
	projects := t.TempDir()
	t.Setenv(fakeProjectsEnv, projects)
	a := &Agent{Command: os.Args[0], Projects: projects, Engine: filepath.Join(t.TempDir(), "engine")}
	t.Cleanup(a.Close)
	return a
}

type answer struct {
	native *apppb.BridgeNative
	window int64
	text   string
	calls  []*apppb.BridgeToolCall
	stop   apppb.BridgeStopReason
	err    *apppb.BridgeError
}

var callerA = app.BridgeCaller{Node: "node-a", Session: "session-a"}

func serve(t *testing.T, a *Agent, turn *apppb.BridgeTurn) answer {
	t.Helper()
	return serveAs(t, a, callerA, turn)
}

func serveAs(t *testing.T, a *Agent, caller app.BridgeCaller, turn *apppb.BridgeTurn) answer {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var got answer
	data := append([]byte(nil), turn.GetNative().GetData()...)
	err := a.Serve(ctx, caller, nil, turn, func(e *apppb.BridgeEvent) error {
		switch k := e.GetKind().(type) {
		case *apppb.BridgeEvent_Native:
			d := k.Native
			if d.Offset == 0 {
				data = nil
			}
			if d.Offset != uint64(len(data)) {
				t.Fatal("native delta offset")
			}
			data = append(data, d.Data...)
			if len(d.Mac) != 0 {
				got.native = &apppb.BridgeNative{Data: append([]byte(nil), data...), Binding: d.Binding, Mac: d.Mac}
			}
		case *apppb.BridgeEvent_Text:
			got.text += k.Text
		case *apppb.BridgeEvent_Call:
			got.calls = append(got.calls, k.Call)
		case *apppb.BridgeEvent_Usage:
			got.window = k.Usage.GetContextWindow()
		case *apppb.BridgeEvent_Stop:
			got.stop = k.Stop.GetReason()
		case *apppb.BridgeEvent_Error:
			got.err = k.Error
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func user(s string) *apppb.BridgeItem {
	return &apppb.BridgeItem{Kind: &apppb.BridgeItem_User{User: s}}
}
func assistant(s string) *apppb.BridgeItem {
	return &apppb.BridgeItem{Kind: &apppb.BridgeItem_Assistant{Assistant: s}}
}
func call(c *apppb.BridgeToolCall) *apppb.BridgeItem {
	return &apppb.BridgeItem{Kind: &apppb.BridgeItem_Call{Call: c}}
}
func result(id, text string) *apppb.BridgeItem {
	return &apppb.BridgeItem{Kind: &apppb.BridgeItem_Result{Result: &apppb.BridgeToolResult{CallId: id, Text: text}}}
}

var echoTool = []*apppb.BridgeTool{{Name: "echo", Schema: `{"type":"object"}`}}

func TestEngineParksToolCallsUntilTheNextRequest(t *testing.T) {
	a := newEngine(t)
	items := []*apppb.BridgeItem{user("use the tool")}
	first := serve(t, a, &apppb.BridgeTurn{Conversation: "c", Items: items, Tools: echoTool})
	if first.stop != apppb.BridgeStopReason_BRIDGE_STOP_REASON_TOOL || len(first.calls) != 1 ||
		first.calls[0].GetName() != "echo" || first.calls[0].GetArguments() != `{"say":"hi"}` {
		t.Fatalf("first answer %+v", first)
	}
	c := first.calls[0]
	items = append(items, assistant(first.text), call(c), result(c.GetId(), "echoed"))
	second := serve(t, a, &apppb.BridgeTurn{Conversation: "c", Items: items, Tools: echoTool})
	if second.stop != apppb.BridgeStopReason_BRIDGE_STOP_REASON_END || second.text != "got echoed" {
		t.Fatalf("second answer %+v", second)
	}
	// The same Claude Code goes on: it has had one message only.
	items = append(items, assistant(second.text), user("and now"))
	third := serve(t, a, &apppb.BridgeTurn{Conversation: "c", Items: items, Tools: echoTool})
	if third.text != "message 2" {
		t.Fatalf("third answer %+v", third)
	}
}

func TestEngineRebuildsContextFromCallerAfterRelease(t *testing.T) {
	a := newEngine(t)
	first := serve(t, a, &apppb.BridgeTurn{Conversation: "c", Items: []*apppb.BridgeItem{user("remember synthetic detail")}})
	if err := a.Release(context.Background(), callerA.Session, true); err != nil {
		t.Fatal(err)
	}
	next := &apppb.BridgeTurn{Conversation: "c", Items: []*apppb.BridgeItem{
		user("remember synthetic detail"), assistant(first.text), user("continue"),
	}}
	if got := serve(t, a, next); got.text != "message 1" {
		t.Fatalf("new process: %+v", got)
	}
	records, err := filepath.Glob(filepath.Join(a.Projects, "*", "*.jsonl"))
	if err != nil || len(records) != 1 {
		t.Fatalf("new process records: %v (%v)", records, err)
	}
	received, err := os.ReadFile(records[0])
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"remember synthetic detail", first.text, "continue"} {
		if !strings.Contains(string(received), text) {
			t.Fatalf("new process lost caller context %q: %s", text, received)
		}
	}
}

func TestEngineReportsWhatItSeesOfItsPlansLimits(t *testing.T) {
	a := newEngine(t)
	var seen []*apppb.LimitWindow
	caller := callerA
	caller.Limits = func(_ context.Context, windows []*apppb.LimitWindow) error {
		seen = append(seen, windows...)
		return nil
	}
	got := serveAs(t, a, caller, &apppb.BridgeTurn{Items: []*apppb.BridgeItem{user("near the limit")}})
	if got.stop != apppb.BridgeStopReason_BRIDGE_STOP_REASON_END || len(seen) != 3 ||
		seen[0].GetId() != "five_hour" || seen[0].GetUsedFraction() != 0.4 {
		t.Fatalf("limits %v, answer %+v", seen, got)
	}
}

// A prompt over the model's window is told as such, with its numbers, so
// that the requester's agent compacts rather than retries.
func TestEngineReportsAPromptTooLong(t *testing.T) {
	got := serve(t, newEngine(t), &apppb.BridgeTurn{Items: []*apppb.BridgeItem{user("this is too long")}})
	if e := got.err; e.GetKind() != apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_INVALID || e.GetReason() != apppb.BridgeErrorReason_BRIDGE_ERROR_REASON_CONTEXT_LENGTH ||
		e.GetTokens() != 1234 || e.GetWindow() != 1000 {
		t.Fatalf("failure %v", e)
	}
}

// A request the model's API fails is logged with why, by the API's status
// and error type, and none of the conversation.
func TestEngineLogsWhyARequestFailed(t *testing.T) {
	var logged bytes.Buffer
	defer slog.SetDefault(slog.Default())
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, nil)))
	got := serve(t, newEngine(t), &apppb.BridgeTurn{Conversation: "c", Items: []*apppb.BridgeItem{user("private words, overloaded")}})
	if got.err.GetKind() != apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_BUSY {
		t.Fatalf("failure %v", got.err)
	}
	var line string
	for l := range strings.Lines(logged.String()) {
		if strings.Contains(l, `msg="bridge turn answered"`) {
			line = l
		}
	}
	for _, want := range []string{"outcome=failed", "cause=overloaded", "status=529", "error_type=overloaded_error"} {
		if !strings.Contains(line, want) {
			t.Errorf("no %s in %q", want, line)
		}
	}
	if strings.Contains(logged.String(), "private") {
		t.Error("the log carries the conversation")
	}
}

// A turn Claude Code closes for a resumed record's unfinished background
// tasks, before this message's, is not taken for the answer.
func TestEngineAnswersPastTheTurnOfUnfinishedTasks(t *testing.T) {
	got := serve(t, newEngine(t), &apppb.BridgeTurn{Items: []*apppb.BridgeItem{user("with unfinished tasks")}})
	if got.err != nil || !strings.Contains(got.text, "message") {
		t.Fatalf("answer %+v %v", got, got.err)
	}
}

// A model Claude Code cannot reach fails the request in bounded time and
// ends the run, rather than leaving the requester waiting on its retries.
func TestEngineFailsARequestTheModelNeverStartsAnswering(t *testing.T) {
	defer func(w time.Duration) { modelWait = w }(modelWait)
	modelWait = 200 * time.Millisecond
	a := newEngine(t)
	got := serve(t, a, &apppb.BridgeTurn{Conversation: "c", Items: []*apppb.BridgeItem{user("the model is unreachable")}})
	if e := got.err; e.GetKind() != apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_FAILED || !strings.Contains(e.GetMessage(), "cannot reach") {
		t.Fatalf("failure %v", e)
	}
	// The next request is answered by a Claude Code of its own.
	next := serve(t, a, &apppb.BridgeTurn{Conversation: "c", Items: []*apppb.BridgeItem{user("the model is unreachable"), assistant(""), user("reachable again")}})
	if next.err != nil {
		t.Fatalf("next answer %+v %v", next, next.err)
	}
}

// A turn Claude Code ends on a usage limit is told as the limit, in its
// words, even when it does not mark it an error.
func TestEngineReportsAUsageLimitItDoesNotMarkAnError(t *testing.T) {
	got := serve(t, newEngine(t), &apppb.BridgeTurn{Items: []*apppb.BridgeItem{user("over the plan")}})
	if e := got.err; e.GetKind() != apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_QUOTA || !strings.Contains(e.GetMessage(), "5-hour limit") {
		t.Fatalf("failure %v", e)
	}
}

func TestEngineReportsLimitsSaidAfterTheModelStopped(t *testing.T) {
	a := newEngine(t)
	var seen []*apppb.LimitWindow
	caller := callerA
	caller.Limits = func(_ context.Context, windows []*apppb.LimitWindow) error {
		seen = append(seen, windows...)
		return nil
	}
	got := serveAs(t, a, caller, &apppb.BridgeTurn{Items: []*apppb.BridgeItem{user("near the limit, said late")}})
	if got.stop != apppb.BridgeStopReason_BRIDGE_STOP_REASON_END || len(seen) != 3 {
		t.Fatalf("limits %v, answer %+v", seen, got)
	}
}

func TestEngineAnswersWhenItsLimitsCannotBeKept(t *testing.T) {
	a := newEngine(t)
	caller := callerA
	caller.Limits = func(context.Context, []*apppb.LimitWindow) error {
		return errors.New("store unavailable")
	}
	got := serveAs(t, a, caller, &apppb.BridgeTurn{Items: []*apppb.BridgeItem{user("near the limit")}})
	if got.stop != apppb.BridgeStopReason_BRIDGE_STOP_REASON_END || got.err != nil || got.text != "message 1" {
		t.Fatalf("answer %+v", got)
	}
}

func TestEngineStartsAnewWhenTheConversationChanged(t *testing.T) {
	a := newEngine(t)
	items := []*apppb.BridgeItem{user("hello")}
	first := serve(t, a, &apppb.BridgeTurn{Conversation: "c", Items: items})
	// The requester rewrote what it said first, as compacting does.
	items = []*apppb.BridgeItem{user("summary of hello"), assistant(first.text), user("next")}
	again := serve(t, a, &apppb.BridgeTurn{Conversation: "c", Items: items})
	if again.text != "message 1" {
		t.Fatalf("a changed conversation went on in the old run: %+v", again)
	}
	// Results for calls never made start anew rather than reaching a run.
	items = []*apppb.BridgeItem{user("hello"), assistant("x"), call(&apppb.BridgeToolCall{Id: "toolu_x", Name: "echo", Arguments: "{}"}), result("toolu_x", "y")}
	odd := serve(t, a, &apppb.BridgeTurn{Conversation: "c", Items: items})
	if odd.text != "message 1" {
		t.Fatalf("unknown results %+v", odd)
	}
}

// An answer cut off before it said anything keeps its run: the
// requester's retry, the same request with a note added, goes on in it,
// its cache warm, where an edited one starts anew.
func TestEngineRetriesACutAnswerInTheSameRun(t *testing.T) {
	a := newEngine(t)
	items := []*apppb.BridgeItem{user("hello")}
	first := serve(t, a, &apppb.BridgeTurn{Conversation: "c", Items: items})
	items = append(items, assistant(first.text), user("drop the stream"))
	if got := serve(t, a, &apppb.BridgeTurn{Conversation: "c", Items: items}); got.err == nil {
		t.Fatalf("cut answer: %+v", got)
	}
	retry := append(slices.Clone(items), user("Your response above was cut off."))
	if got := serve(t, a, &apppb.BridgeTurn{Conversation: "c", Items: retry}); got.text != "message 3" {
		t.Fatalf("retry did not go on in the run: %+v", got)
	}
	// After it, the run goes on as usual.
	retry = append(retry, assistant("message 3"), user("next"))
	if got := serve(t, a, &apppb.BridgeTurn{Conversation: "c", Items: retry}); got.text != "message 4" {
		t.Fatalf("after the retry: %+v", got)
	}
	// A retry whose history changed is a new run's.
	items = []*apppb.BridgeItem{user("hi"), assistant("x"), user("drop the stream")}
	serve(t, a, &apppb.BridgeTurn{Conversation: "d", Items: items})
	items = []*apppb.BridgeItem{user("edited"), assistant("x"), user("again")}
	if got := serve(t, a, &apppb.BridgeTurn{Conversation: "d", Items: items}); got.text != "message 1" {
		t.Fatalf("edited retry: %+v", got)
	}
}

func TestEngineKeepsSessionsApart(t *testing.T) {
	a := newEngine(t)
	turn := &apppb.BridgeTurn{Items: []*apppb.BridgeItem{user("use the tool")}, Tools: echoTool}
	first := serve(t, a, turn)
	c := first.calls[0]
	next := &apppb.BridgeTurn{Tools: echoTool,
		Items: []*apppb.BridgeItem{user("use the tool"), assistant(first.text), call(c), result(c.GetId(), "secret")}}
	// Another session opening the same way, on the same Node, cannot
	// answer the first one's parked call: it gets a run of its own.
	var seen atomic.Bool
	err := a.Serve(context.Background(), app.BridgeCaller{Node: "node-a", Session: "session-b"}, nil, next, func(e *apppb.BridgeEvent) error {
		seen.Store(seen.Load() || strings.Contains(e.GetText(), "got secret"))
		return nil
	})
	if err != nil || seen.Load() {
		t.Fatalf("another session reached the parked call (err %v)", err)
	}
}

func TestEngineEndsAReleasedSessionsRuns(t *testing.T) {
	a := newEngine(t)
	callerB := app.BridgeCaller{Node: "node-a", Session: "session-b"}
	turn := &apppb.BridgeTurn{Items: []*apppb.BridgeItem{user("use the tool")}, Tools: echoTool}
	parked := serve(t, a, turn)
	other := serveAs(t, a, callerB, turn)
	if err := a.Release(context.Background(), callerA.Session, true); err != nil {
		t.Fatal(err)
	}
	// The released session's Claude Code is gone with the call it waited
	// on: its result is told to a new one.
	c := parked.calls[0]
	items := []*apppb.BridgeItem{user("use the tool"), assistant(parked.text), call(c), result(c.GetId(), "echoed")}
	if again := serve(t, a, &apppb.BridgeTurn{Items: items, Tools: echoTool}); again.text == "got echoed" {
		t.Fatalf("a released session's run went on: %+v", again)
	}
	// The other session's run is its own, and goes on.
	c = other.calls[0]
	items = []*apppb.BridgeItem{user("use the tool"), assistant(other.text), call(c), result(c.GetId(), "echoed")}
	if again := serveAs(t, a, callerB, &apppb.BridgeTurn{Items: items, Tools: echoTool}); again.text != "got echoed" {
		t.Fatalf("another session's run ended: %+v", again)
	}
}

// A stopped turn ends only the runs it left waiting on calls, whose
// results will not come: a run between turns goes on, its model reading
// what it read before; the session archived, it ends too.
func TestEngineKeepsRunsBetweenTurnsWhenATurnStops(t *testing.T) {
	a := newEngine(t)
	log := filepath.Join(t.TempDir(), "requests")
	t.Setenv(fakeRequestsEnv, log)
	main := []*apppb.BridgeItem{user("main task")}
	first := serve(t, a, &apppb.BridgeTurn{Conversation: "c", Items: main})
	sub := []*apppb.BridgeItem{user("subagent: use the tool")}
	parked := serve(t, a, &apppb.BridgeTurn{Conversation: "c", Items: sub, Tools: echoTool})
	if err := a.Release(context.Background(), callerA.Session, false); err != nil {
		t.Fatal(err)
	}
	c := parked.calls[0]
	sub = append(sub, assistant(parked.text), call(c), result(c.GetId(), "echoed"))
	if got := serve(t, a, &apppb.BridgeTurn{Conversation: "c", Items: sub, Tools: echoTool}); got.text == "got echoed" {
		t.Fatalf("a run waiting on calls went on past a stopped turn: %+v", got)
	}
	main = append(main, assistant(first.text), user("main next"))
	second := serve(t, a, &apppb.BridgeTurn{Conversation: "c", Items: main})
	if second.text != "message 2" {
		t.Fatalf("a run between turns ended with a stopped turn: %+v", second)
	}
	reads := readsOf(t, log, "main task")
	if len(reads) != 2 || !slices.Equal(reads[1][:len(reads[0])], reads[0]) {
		t.Fatalf("the model did not read on from what it read: %q", reads)
	}
	if err := a.Release(context.Background(), callerA.Session, true); err != nil {
		t.Fatal(err)
	}
	main = append(main, assistant(second.text), user("main last"))
	if got := serve(t, a, &apppb.BridgeTurn{Conversation: "c", Items: main}); got.text == "message 3" {
		t.Fatalf("a run went on past its session's end: %+v", got)
	}
}

func TestEngineErasesReleasedRunsAndHidesThemWhileRunning(t *testing.T) {
	a := newEngine(t)
	turn := &apppb.BridgeTurn{Items: []*apppb.BridgeItem{user("hello")}}
	serve(t, a, turn)
	transcripts, _ := filepath.Glob(filepath.Join(a.Projects, "*", "*.jsonl"))
	if len(transcripts) != 1 {
		t.Fatalf("fake did not plant its transcript: %v", transcripts)
	}
	// A normal user session is neither hidden nor removed by engine cleanup.
	userFolder := filepath.Join(a.Projects, "user-project")
	if err := os.MkdirAll(userFolder, 0o700); err != nil {
		t.Fatal(err)
	}
	userPath := filepath.Join(userFolder, newID()+".jsonl")
	if err := os.WriteFile(userPath, []byte(prompt("/synthetic/project", "user session")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if past, err := a.History(context.Background(), 10); err != nil || len(past) != 1 || past[0].Title != "user session" {
		t.Fatalf("history lists %v (%v)", past, err)
	}
	if err := a.Release(context.Background(), callerA.Session, true); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{filepath.Dir(transcripts[0])} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("released run retained %s: %v", path, err)
		}
	}
	if _, err := os.Stat(userPath); err != nil {
		t.Fatalf("user transcript lost: %v", err)
	}
	// A new process gets the caller's history, with no engine record to resume.
	turn.Items = append(turn.Items, assistant("message 1"), user("next"))
	if again := serve(t, a, turn); again.text != "message 1" {
		t.Fatalf("released run was resumed: %+v", again)
	}
}

func TestEngineAsksToCompactWhatItsModelCannotHold(t *testing.T) {
	a := newEngine(t)
	first := serve(t, a, &apppb.BridgeTurn{Items: []*apppb.BridgeItem{user("hello")}})
	// Once the model has said its window, the requester hears it.
	again := serve(t, a, &apppb.BridgeTurn{Items: []*apppb.BridgeItem{user("hello"), assistant(first.text), user("next")}})
	if again.window != fakeWindow {
		t.Fatalf("window told %d", again.window)
	}
	// A conversation new to the engine, longer than that, is not told.
	long := []*apppb.BridgeItem{user(strings.Repeat("word ", 4*fakeWindow)), assistant("ok"), user("next")}
	got := serveAs(t, a, app.BridgeCaller{Node: "node-a", Session: "session-b"}, &apppb.BridgeTurn{Items: long})
	if got.err.GetReason() != apppb.BridgeErrorReason_BRIDGE_ERROR_REASON_CONTEXT_LENGTH || got.err.GetWindow() != fakeWindow || !strings.HasPrefix(got.err.GetMessage(), "prompt is too long") {
		t.Fatalf("a conversation over the window: %+v", got)
	}
}

// A model asked runs exactly as named, Claude Code's own "opus" and a
// long-context "opus[1m]" as they are, or the turn is refused; only none
// asked takes a default.
func TestEngineRunsTheModelAskedOrRefusesIt(t *testing.T) {
	listing := &app.Provider{Name: "Endpoint", Models: []string{"claude-a-1", "claude-b-1"}}
	open := &app.Provider{Name: "Open"}
	for _, c := range []struct {
		p           *app.Provider
		asked, want string
		refusal     string
	}{
		{p: listing, asked: "claude-b-1", want: "claude-b-1"},
		{p: listing, asked: "", want: "claude-a-1"},
		{p: listing, asked: "claude-c-1", refusal: "provider Endpoint does not list model claude-c-1"},
		{p: open, asked: "glm-4.6", want: "glm-4.6"},
		{p: nil, asked: "opus", want: "opus"},
		{p: nil, asked: "opus[1m]", want: "opus[1m]"},
		{p: nil, asked: "haiku", want: "haiku"},
		{p: nil, asked: "claude-x-1[1m]", want: "claude-x-1[1m]"},
		{p: nil, asked: "", want: ""},
		{p: nil, asked: "--settings", refusal: "Claude Code's own sign-in does not list model --settings"},
		{p: listing, asked: "opus", refusal: "provider Endpoint does not list model opus"},
	} {
		got, refused := engineModel(c.p, c.asked)
		switch {
		case c.refusal == "" && (refused != nil || got != c.want):
			t.Errorf("%q: got %q, %v; want %q", c.asked, got, refused, c.want)
		case c.refusal != "" && (refused == nil || !strings.Contains(refused.Error(), c.refusal) || refused.Kind != apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_REFUSED):
			t.Errorf("%q: got %q, %v; want refusal %q", c.asked, got, refused, c.refusal)
		}
	}
	// The refusal is the turn's answer, as the requester's agent shows it.
	got := serve(t, newEngine(t), &apppb.BridgeTurn{Model: "-x", Items: []*apppb.BridgeItem{user("hello")}})
	if got.err.GetKind() != apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_REFUSED || !strings.Contains(got.err.GetMessage(), "does not list model -x") || got.text != "" {
		t.Fatalf("answer %+v", got)
	}
}

func TestExitOverridesInChildAndSettings(t *testing.T) {
	a := newEngine(t)
	a.EngineOnly = true
	root, err := engineRoot(a.Engine)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("SYNTHETIC_ENGINE_ROOT", root)
	for _, entry := range exitQuiet {
		k, _, _ := strings.Cut(entry, "=")
		t.Setenv(k, "conflict")
	}
	for _, provider := range []*app.Provider{nil, {Kind: apppb.ProviderKind_PROVIDER_KIND_ENDPOINT, Models: []string{"claude-fake"}}} {
		turn := &apppb.BridgeTurn{Model: "claude-fake", Items: []*apppb.BridgeItem{user("hello"), assistant("message 1"), user("next")}}
		stopped := false
		err = a.Serve(t.Context(), callerA, provider, turn, func(ev *apppb.BridgeEvent) error { stopped = stopped || ev.GetStop() != nil; return nil })
		if err != nil || !stopped {
			t.Fatalf("child did not finish: %v", err)
		}
		if err = a.Release(t.Context(), callerA.Session, true); err != nil {
			t.Fatal(err)
		}
		if dirs, _ := os.ReadDir(filepath.Join(root, "work")); len(dirs) != 0 {
			t.Fatal("work retained")
		}
		if dirs, _ := os.ReadDir(a.Projects); len(dirs) != 0 {
			t.Fatal("project link retained")
		}
	}
}

func TestEngineLiveRunsDoNotCrossGrants(t *testing.T) {
	a := newEngine(t)
	caller := callerA
	caller.GrantID = "first"
	turn := &apppb.BridgeTurn{Conversation: "synthetic", Items: []*apppb.BridgeItem{user("hello")}}
	first := serveAs(t, a, caller, turn)
	turn.Items = append(turn.Items, assistant(first.text), user("continue"))
	caller.GrantID = "second"
	if got := serveAs(t, a, caller, turn); got.text != "message 1" {
		t.Fatal("another grant resumed the live process")
	}
}

func checkQuietChild() {
	i := slices.Index(os.Args, "--settings")
	var config struct{ Env map[string]string }
	if i < 0 || json.Unmarshal([]byte(os.Args[i+1]), &config) != nil {
		os.Exit(21)
	}
	for k, v := range map[string]string{"DISABLE_TELEMETRY": "1", "DISABLE_ERROR_REPORTING": "1", "DISABLE_AUTOUPDATER": "1", "CLAUDE_CODE_ENABLE_TELEMETRY": "0", "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC": "1"} {
		if os.Getenv(k) != v || config.Env[k] != v {
			os.Exit(22)
		}
	}
}

func TestEngineSweepsProjectsThroughSymlink(t *testing.T) {
	a := newEngine(t)
	parent := t.TempDir()
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(parent, alias); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	a.Engine = filepath.Join(alias, "engine")
	physical, err := filepath.EvalSymlinks(parent)
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(physical, "engine")
	// Both spellings can outlive their targets after an interrupted cleanup.
	for name, target := range map[string]string{
		"prime":  filepath.Join(a.Engine, "vandra-prime-old", "project"),
		"bridge": filepath.Join(root, "projects", "bridge"),
		"other":  filepath.Join(root+"-other", "projects", "other"),
	} {
		if err := os.Symlink(target, filepath.Join(a.Projects, name)); err != nil {
			t.Fatal(err)
		}
	}
	turn := &apppb.BridgeTurn{Items: []*apppb.BridgeItem{user("hello")}}
	r, _, err := a.startKeptRun(t.Context(), callerA, nil, turn, "claude-fake", newID(), "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	defer r.close()
	for _, name := range []string{"prime", "bridge"} {
		if _, err := os.Lstat(filepath.Join(a.Projects, name)); !os.IsNotExist(err) {
			t.Fatalf("stale project %s: %v", name, err)
		}
	}
	if _, err := os.Readlink(filepath.Join(a.Projects, "other")); err != nil {
		t.Fatal("unrelated link removed")
	}
	target, err := os.Readlink(r.project)
	if err != nil || target != filepath.Join(root, "projects", filepath.Base(r.project)) || filepath.Dir(r.dir) != root {
		t.Fatalf("noncanonical project or scratch path: %v", err)
	}
}
