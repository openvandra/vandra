//go:build codexreal

package codex

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/internal/fakemodel"
	"github.com/openvandra/vandra/internal/apppb"
)

type engineRequest struct {
	tools []string
	// fresh is a new thread told the conversation so far; seeded, one
	// given it as its own history.
	fresh, seeded bool
	// results are every call output given, outputs those since the last
	// user message.
	results   []string
	outputs   []string
	developer string
	texts     []string
	body      string
	auth      string
}

type engineModel struct {
	mu       sync.Mutex
	requests []engineRequest
	// threads are the prompt cache keys, Codex's thread ids, asked for.
	threads map[string]bool
}

func (m *engineModel) snapshot() []engineRequest {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.requests)
}

// This Responses handler belongs to the engine tests; the adapter's fake
// model keeps exercising its native tools and approval behavior separately.
func (m *engineModel) serve(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	var body struct {
		Thread string            `json:"prompt_cache_key"`
		Tools  []json.RawMessage `json:"tools"`
		Input  []struct {
			Type    string          `json:"type"`
			Role    string          `json:"role"`
			Output  json.RawMessage `json:"output"`
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"input"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	got := engineRequest{body: string(raw), auth: r.Header.Get("Authorization")}
	var flatten func([]json.RawMessage, string)
	flatten = func(tools []json.RawMessage, ns string) {
		for _, raw := range tools {
			var tool struct {
				Type  string            `json:"type"`
				Name  string            `json:"name"`
				Tools []json.RawMessage `json:"tools"`
			}
			_ = json.Unmarshal(raw, &tool)
			if tool.Type == "namespace" {
				flatten(tool.Tools, tool.Name+":")
			} else {
				name := tool.Name
				if name == "" {
					name = tool.Type
				}
				got.tools = append(got.tools, ns+name)
			}
		}
	}
	flatten(body.Tools, "")
	var prompt string
	m.mu.Lock()
	first := !m.threads[body.Thread]
	if m.threads == nil {
		m.threads = map[string]bool{}
	}
	m.threads[body.Thread] = true
	m.mu.Unlock()
	for _, in := range body.Input {
		got.seeded = got.seeded || first && (in.Type == "function_call" || in.Role == "assistant")
		if in.Type == "function_call_output" {
			var text string
			if json.Unmarshal(in.Output, &text) != nil {
				var parts []struct {
					Text string `json:"text"`
				}
				_ = json.Unmarshal(in.Output, &parts)
				for _, part := range parts {
					text += part.Text
				}
			}
			got.outputs = append(got.outputs, text)
			got.results = append(got.results, text)
		}
		var texts []string
		for _, c := range in.Content {
			texts = append(texts, c.Text)
			got.texts = append(got.texts, c.Text)
			got.fresh = got.fresh || strings.Contains(c.Text, "<conversation_so_far>")
		}
		if in.Role == "developer" {
			got.developer += strings.Join(texts, "\n")
		}
		if in.Role == "user" {
			prompt = strings.Join(texts, "\n")
			got.outputs = nil
		}
	}
	m.mu.Lock()
	m.requests = append(m.requests, got)
	m.mu.Unlock()
	w.Header().Set("content-type", "text/event-stream")
	send := func(ev map[string]any) {
		b, _ := json.Marshal(ev)
		_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", ev["type"], b)
		w.(http.Flusher).Flush()
	}
	id := fmt.Sprintf("resp_%d", time.Now().UnixNano())
	send(map[string]any{"type": "response.created", "response": map[string]any{"id": id}})
	text := "warm"
	n := 0
	switch {
	case got.fresh || got.seeded:
		text = "fresh"
	case len(got.outputs) > 0:
		text = "got " + strings.Join(got.outputs, ",")
	case strings.Contains(prompt, "use two tools"):
		n = 2
	case strings.Contains(prompt, "use the tool"):
		n = 1
	}
	if n > 0 {
		for i := 0; i < n; i++ {
			name := "echo"
			if i > 0 {
				for _, offered := range got.tools {
					if offered != "echo" {
						name = offered
						break
					}
				}
			}
			it := map[string]any{"type": "function_call", "id": fmt.Sprintf("fc_%s_%d", id, i), "call_id": fmt.Sprintf("call_%s_%d", id, i), "name": name, "arguments": `{"say":"hi"}`}
			send(map[string]any{"type": "response.output_item.added", "output_index": i, "item": it})
			send(map[string]any{"type": "response.output_item.done", "output_index": i, "item": it})
		}
	} else {
		it := map[string]any{"type": "message", "role": "assistant", "id": "msg_" + id, "content": []any{}}
		send(map[string]any{"type": "response.output_item.added", "output_index": 0, "item": it})
		send(map[string]any{"type": "response.output_text.delta", "output_index": 0, "content_index": 0, "item_id": "msg_" + id, "delta": text})
		it["content"] = []any{map[string]any{"type": "output_text", "text": text}}
		send(map[string]any{"type": "response.output_item.done", "output_index": 0, "item": it})
	}
	send(map[string]any{"type": "response.completed", "response": map[string]any{"id": id, "usage": map[string]any{
		"input_tokens": 1000, "input_tokens_details": map[string]any{"cached_tokens": 600}, "output_tokens": 50, "output_tokens_details": map[string]any{"reasoning_tokens": 20}, "total_tokens": 1050,
	}}})
}

type engineAnswer struct {
	text  string
	calls []*apppb.BridgeToolCall
	stop  apppb.BridgeStopReason
	usage *apppb.BridgeUsage
}

func engineServe(t *testing.T, a *Agent, session string, turn *apppb.BridgeTurn) engineAnswer {
	t.Helper()
	return engineServeWithProvider(t, a, session, turn, engineTestProvider(t, a))
}

func engineServeWithProvider(t *testing.T, a *Agent, session string, turn *apppb.BridgeTurn, p *app.Provider) engineAnswer {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var got engineAnswer
	first := true
	err := a.Serve(ctx, app.BridgeCaller{Node: "node-a", Session: session}, p, turn, func(e *apppb.BridgeEvent) error {
		if first {
			if _, ok := e.GetKind().(*apppb.BridgeEvent_Model); !ok || e.GetModel() == "" || p != nil && e.GetModel() != "fake-model" {
				t.Errorf("first event must name the answering model: %v", e)
			}
			first = false
		}
		switch k := e.GetKind().(type) {
		case *apppb.BridgeEvent_Text:
			got.text += k.Text
		case *apppb.BridgeEvent_Call:
			got.calls = append(got.calls, k.Call)
		case *apppb.BridgeEvent_Stop:
			got.stop = k.Stop.GetReason()
		case *apppb.BridgeEvent_Usage:
			got.usage = k.Usage
		case *apppb.BridgeEvent_Error:
			return fmt.Errorf("bridge error: %v", k.Error)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if first {
		t.Fatal("no model event")
	}
	return got
}

func bridgeUser(text string) *apppb.BridgeItem {
	return &apppb.BridgeItem{Kind: &apppb.BridgeItem_User{User: text}}
}
func bridgeAssistant(text string) *apppb.BridgeItem {
	return &apppb.BridgeItem{Kind: &apppb.BridgeItem_Assistant{Assistant: text}}
}
func bridgeCall(c *apppb.BridgeToolCall) *apppb.BridgeItem {
	return &apppb.BridgeItem{Kind: &apppb.BridgeItem_Call{Call: c}}
}
func bridgeResult(id, text string) *apppb.BridgeItem {
	return &apppb.BridgeItem{Kind: &apppb.BridgeItem_Result{Result: &apppb.BridgeToolResult{CallId: id, Text: text}}}
}

var engineEchoTools = []*apppb.BridgeTool{
	{Name: "echo", Schema: `{"type":"object","properties":{"say":{"type":"string"}}}`},
	{Name: "mcp__srv__echo2", Schema: `{"type":"object","properties":{"say":{"type":"string"}}}`},
}

func TestRealEngineParksToolCallsUntilTheNextRequest(t *testing.T) {
	model := &engineModel{}
	a := realAgentWithModel(t, model.serve)
	const system = "Answer this bridged request using its offered tools."
	turn := &apppb.BridgeTurn{Conversation: "c", System: system, Tools: engineEchoTools, Items: []*apppb.BridgeItem{bridgeUser("use the tool")}}
	first := engineServe(t, a, "session-a", turn)
	if first.stop != apppb.BridgeStopReason_BRIDGE_STOP_REASON_TOOL || len(first.calls) != 1 || first.calls[0].GetName() != "echo" || first.calls[0].GetArguments() != `{"say":"hi"}` {
		t.Fatalf("first answer %+v", first)
	}
	if first.usage.GetInput() != 400 || first.usage.GetCacheRead() != 600 || first.usage.GetOutput() != 50 || first.usage.GetReasoning() != 20 {
		t.Fatalf("usage %v", first.usage)
	}
	c := first.calls[0]
	turn.Items = append(turn.Items, bridgeAssistant(first.text), bridgeCall(c), bridgeResult(c.GetId(), "echoed"))
	second := engineServe(t, a, "session-a", turn)
	if second.stop != apppb.BridgeStopReason_BRIDGE_STOP_REASON_END || second.text != "got echoed" {
		t.Fatalf("second answer %+v", second)
	}
	turn.Items = append(turn.Items, bridgeAssistant(second.text), bridgeUser("and now"))
	third := engineServe(t, a, "session-a", turn)
	if third.text != "warm" {
		t.Fatalf("third answer %+v", third)
	}
	_, names, err := engineTools(engineEchoTools)
	if err != nil {
		t.Fatal(err)
	}
	var want []string
	for name := range names {
		want = append(want, name)
	}
	slices.Sort(want)
	requests := model.snapshot()
	if len(requests) != 3 {
		t.Fatalf("model requests %d", len(requests))
	}
	for _, req := range requests {
		list := slices.Clone(req.tools)
		slices.Sort(list)
		t.Logf("tools offered to model: %v", list)
		if !slices.Equal(list, want) {
			t.Errorf("offered tools %v, want exactly %v", list, want)
		}
		if !strings.Contains(req.developer, system) {
			t.Errorf("developer instructions lack requester's system text")
		}
	}
	if !slices.Equal(requests[1].outputs, []string{"echoed"}) {
		t.Fatalf("outputs %q", requests[1].outputs)
	}
	assertEphemeral := func() {
		t.Helper()
		err := filepath.WalkDir(filepath.Join(a.Home, "sessions"), func(path string, entry fs.DirEntry, err error) error {
			if os.IsNotExist(err) {
				return nil
			}
			if err != nil {
				return err
			}
			if !entry.IsDir() {
				t.Errorf("ephemeral engine left session file %s", filepath.Base(path))
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	assertEphemeral()
	a.Close()
	assertEphemeral()
	// Close is reusable, but no old engine thread survives it.
	after := engineServe(t, a, "session-a", turn)
	if after.text != "fresh" {
		t.Fatalf("Close preserved a run: %+v", after)
	}
}

func TestRealEngineAnswersParallelCalls(t *testing.T) {
	model := &engineModel{}
	a := realAgentWithModel(t, model.serve)
	turn := &apppb.BridgeTurn{Conversation: "c", Tools: engineEchoTools, Items: []*apppb.BridgeItem{bridgeUser("use two tools")}}
	first := engineServe(t, a, "session-a", turn)
	if first.stop != apppb.BridgeStopReason_BRIDGE_STOP_REASON_TOOL || len(first.calls) != 2 {
		t.Fatalf("first answer %+v", first)
	}
	if first.calls[0].GetName() != "echo" || first.calls[1].GetName() != "mcp__srv__echo2" {
		t.Fatalf("original names lost: %v", first.calls)
	}
	turn.Items = append(turn.Items, bridgeAssistant(first.text), bridgeCall(first.calls[0]), bridgeCall(first.calls[1]), bridgeResult(first.calls[0].GetId(), "a"), bridgeResult(first.calls[1].GetId(), "b"))
	second := engineServe(t, a, "session-a", turn)
	if second.stop != apppb.BridgeStopReason_BRIDGE_STOP_REASON_END || second.text != "got a,b" {
		t.Fatalf("second answer %+v", second)
	}
	requests := model.snapshot()
	if len(requests) != 2 || !slices.Equal(requests[1].outputs, []string{"a", "b"}) {
		t.Fatalf("requests %+v", requests)
	}
}

func TestRealEngineStartsAnewWhenTheConversationChanged(t *testing.T) {
	model := &engineModel{}
	a := realAgentWithModel(t, model.serve)
	turn := &apppb.BridgeTurn{Conversation: "c", Items: []*apppb.BridgeItem{bridgeUser("hello")}}
	first := engineServe(t, a, "session-a", turn)
	turn.Items = []*apppb.BridgeItem{bridgeUser("summary of hello"), bridgeAssistant(first.text), bridgeUser("next")}
	if again := engineServe(t, a, "session-a", turn); again.text != "fresh" {
		t.Fatalf("rewritten conversation reused a run: %+v", again)
	}
	turn = &apppb.BridgeTurn{Conversation: "tools", Tools: engineEchoTools, Items: []*apppb.BridgeItem{bridgeUser("use the tool")}}
	parked := engineServe(t, a, "session-a", turn)
	c := parked.calls[0]
	turn.Items = append(turn.Items, bridgeAssistant(parked.text), bridgeCall(c), bridgeResult(c.GetId(), "secret"))
	other := engineServe(t, a, "session-b", turn)
	if other.text != "fresh" {
		t.Fatalf("another session reached the parked call: %+v", other)
	}
	owner := engineServe(t, a, "session-a", turn)
	if owner.text != "got secret" {
		t.Fatalf("owner lost its parked call: %+v", owner)
	}
}

func TestRealEngineSeedsANewThreadWithTheConversation(t *testing.T) {
	model := &engineModel{}
	a := realAgentWithModel(t, model.serve)
	c := &apppb.BridgeToolCall{Id: "call_old", Name: "echo", Arguments: `{"say":"before"}`}
	turn := &apppb.BridgeTurn{Conversation: "c", Tools: engineEchoTools, Items: []*apppb.BridgeItem{
		bridgeUser("hello"), bridgeCall(c), bridgeResult(c.GetId(), "said before"), bridgeAssistant("done before"), bridgeUser("and now"),
	}}
	if got := engineServe(t, a, "session-a", turn); got.text != "fresh" {
		t.Fatalf("answer %+v", got)
	}
	req := model.snapshot()[0]
	if !req.seeded || !slices.Contains(req.results, "said before") || !slices.Contains(req.texts, "done before") {
		t.Fatalf("the thread was not given the conversation as its history: %+v", req)
	}
}

func TestRealExitExcludesConfigAndRetainsGlobalInstructions(t *testing.T) {
	model := &engineModel{}
	a := realAgentWithModel(t, model.serve)
	// Credentials stay in the original file. The engine CLI alone reads it.
	auth := filepath.Join(a.Home, "auth.json")
	const credentials = `{"OPENAI_API_KEY":"synthetic-engine-key"}`
	binary, err := exec.LookPath("codex")
	if err != nil {
		t.Fatal(err)
	}
	a.Command = filepath.Join(t.TempDir(), "codex-engine")
	quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'" }
	stderr := filepath.Join(a.Home, "engine-stderr.log")
	base := engineTestProvider(t, a).BaseURL
	provider := `model_providers.fixture={name="Fixture",base_url=` + strconv.Quote(base) + `,wire_api="responses",requires_openai_auth=true}`
	wrapper := "#!/bin/sh\nexec " + quote(binary) + " \"$@\" -c " + quote(`model_provider="fixture"`) + " -c " + quote(provider) + " -c " + quote(`model="fake-model"`) + " -c " + quote("chatgpt_base_url="+strconv.Quote(base)) + " 2>" + quote(stderr) + "\n"
	t.Cleanup(func() {
		if t.Failed() {
			if b, err := os.ReadFile(stderr); err == nil {
				t.Logf("engine stderr: %s", b)
			}
		}
	})
	if err := os.WriteFile(a.Command, []byte(wrapper), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(auth, []byte(credentials), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{
		"AGENTS.md":            "EXIT_GLOBAL_agents",
		"AGENTS.override.md":   "EXIT_GLOBAL_override_agents",
		"instructions.md":      "HOST_ONLY_model_instructions",
		"skills/host/SKILL.md": "---\nname: host\ndescription: HOST_ONLY_skill\n---\nHOST_ONLY_skill_body",
		"prompts/host.md":      "HOST_ONLY_prompt",
	} {
		path := filepath.Join(a.Home, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	project := t.TempDir()
	for name, text := range map[string]string{
		"AGENTS.md":                    "HOST_ONLY_project_agents",
		".codex/config.toml":           `developer_instructions = "HOST_ONLY_project_config"`,
		".agents/skills/host/SKILL.md": "---\nname: host\ndescription: HOST_ONLY_user_skill\n---\nHOST_ONLY_body",
	} {
		path := filepath.Join(project, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(project, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", project)
	t.Setenv("TMPDIR", project)
	config := filepath.Join(a.Home, "config.toml")
	b, err := os.ReadFile(config)
	if err != nil {
		t.Fatal(err)
	}
	// The original home supplies native auth; controllable config is overridden.
	planted := "compact_prompt = \"HOST_ONLY_compact\"\nexperimental_compact_prompt_file = " + strconv.Quote(filepath.Join(a.Home, "instructions.md")) + "\ndeveloper_instructions = \"HOST_ONLY_developer\"\nmodel_instructions_file = " + strconv.Quote(filepath.Join(a.Home, "instructions.md")) + "\nnotify = [\"touch\", " + strconv.Quote(filepath.Join(a.Home, "HOST_ONLY_notify_ran")) + "]\n"
	if err := os.WriteFile(config, append([]byte(planted), b...), 0o600); err != nil {
		t.Fatal(err)
	}
	before, err := filepath.Glob(filepath.Join(a.EngineState, "vandra-codex-engine-*"))
	if err != nil {
		t.Fatal(err)
	}
	turn := &apppb.BridgeTurn{Conversation: "isolated", System: "Caller instructions", Tools: engineEchoTools, Items: []*apppb.BridgeItem{bridgeUser("EXIT_CONVERSATION_sentinel")}}
	engineServeWithProvider(t, a, "session-a", turn, nil)
	for _, req := range model.snapshot() {
		if req.auth != "Bearer synthetic-engine-key" {
			t.Fatal("CLI did not retain the host file sign-in")
		}
		// Codex loads the global override in preference to AGENTS.md, including
		// when the Exit confines the rest of its configuration.
		if !strings.Contains(req.body, "EXIT_GLOBAL_override_agents") {
			t.Fatal("global AGENTS.override.md did not reach the model")
		}
		if strings.Contains(req.body, "HOST_ONLY") {
			t.Fatalf("host configuration reached model: %s", req.body)
		}
		if strings.Contains(strings.Join(req.texts, "\n"), "sandbox_mode") {
			t.Error("Exit sandbox mode reached model input")
		}
		for _, marker := range []string{
			"<permissions instructions>", "`sandbox_mode` is `read-only`", "<environment_context>",
			"vandra-bridge-", "<apps_instructions>", "<collaboration_mode>",
		} {
			if strings.Contains(req.body, marker) {
				t.Errorf("Exit context reached model: %q", marker)
			}
		}
		if len(req.tools) != len(engineEchoTools) {
			t.Fatalf("host tools reached model: %v", req.tools)
		}
	}
	if len(model.snapshot()) != 1 {
		t.Fatalf("requests: %d", len(model.snapshot()))
	}
	if _, err := os.Stat(filepath.Join(a.Home, "HOST_ONLY_notify_ran")); !os.IsNotExist(err) {
		t.Fatal("host notify ran")
	}
	if err := a.Release(context.Background(), "session-a", true); err != nil {
		t.Fatal(err)
	}
	after, err := filepath.Glob(filepath.Join(a.EngineState, "vandra-codex-engine-*"))
	if err != nil || !slices.Equal(before, after) {
		t.Fatalf("engine state retained: before %v, after %v (%v)", before, after, err)
	}
	// The engine's state DB persists, as do Codex's logs beside it; neither
	// may hold the conversation.
	for _, dir := range []string{a.Home, a.EngineState} {
		if err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
			// SQLite removes its -shm and -wal files as connections close.
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			if err != nil {
				return err
			}
			// CLI helper links can outlive their targets; inspect retained files.
			if !entry.Type().IsRegular() {
				return nil
			}
			b, err := os.ReadFile(path)
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			if err != nil {
				return err
			}
			if strings.Contains(string(b), "EXIT_CONVERSATION_sentinel") {
				t.Errorf("conversation retained in %s", path)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	if b, err := os.ReadFile(auth); err != nil || string(b) != credentials {
		t.Fatal("host credentials changed")
	}
}

func engineTestProvider(t *testing.T, a *Agent) *app.Provider {
	t.Helper()
	// The fake endpoint is an explicit provider, independent of Exit config.
	config, err := os.ReadFile(filepath.Join(a.Home, "config.toml"))
	if err != nil {
		t.Fatal(err)
	}
	var base string
	for _, line := range strings.Split(string(config), "\n") {
		if value, ok := strings.CutPrefix(line, "base_url = "); ok {
			base, _ = strconv.Unquote(value)
			break
		}
	}
	secret := filepath.Join(a.Home, "test-provider-key")
	if err := os.WriteFile(secret, []byte("synthetic-provider-key"), 0o600); err != nil {
		t.Fatal(err)
	}
	return &app.Provider{ID: "test", Name: "Test", BaseURL: base, SecretFile: secret, Models: []string{"fake-model"}}
}

// A model asked runs as named or the turn is refused, as the requester's
// agent shows it, before the model is asked anything; only none asked
// takes the provider's default.
func TestRealEngineRunsTheModelAskedOrRefusesIt(t *testing.T) {
	model := &engineModel{}
	a := realAgentWithModel(t, model.serve)
	p := engineTestProvider(t, a)
	for _, c := range []struct {
		p       *app.Provider
		asked   string
		refusal string
	}{
		{p: p, asked: "other-model", refusal: "provider Test does not list model other-model"},
		{p: nil, asked: "other-model", refusal: "Codex's own sign-in does not list model other-model"},
	} {
		var refused *apppb.BridgeError
		turn := &apppb.BridgeTurn{Conversation: "refused", Model: c.asked, Items: []*apppb.BridgeItem{bridgeUser("hello")}}
		err := a.Serve(t.Context(), app.BridgeCaller{Node: "node-a", Session: "session-r"}, c.p, turn, func(e *apppb.BridgeEvent) error {
			if e.GetError() != nil {
				refused = e.GetError()
			}
			return nil
		})
		if err != nil || refused.GetKind() != apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_REFUSED || !strings.Contains(refused.GetMessage(), c.refusal) {
			t.Fatalf("%s: err %v, refusal %v", c.refusal, err, refused)
		}
	}
	if n := len(model.snapshot()); n != 0 {
		t.Fatalf("a refused turn reached the model: %d requests", n)
	}
	engineServeWithProvider(t, a, "session-d", &apppb.BridgeTurn{Conversation: "default", Items: []*apppb.BridgeItem{bridgeUser("hello")}}, p)
	requests := model.snapshot()
	var body struct {
		Model string `json:"model"`
	}
	if len(requests) == 0 || json.Unmarshal([]byte(requests[len(requests)-1].body), &body) != nil || body.Model != "fake-model" {
		t.Fatalf("the default asked %q", body.Model)
	}
}

func TestRealEngineCodeModeKeepsTheCallersExec(t *testing.T) {
	model := fakemodel.NewResponses(t, func(r fakemodel.ResponsesRequest) fakemodel.ResponsesReply {
		if strings.Contains(strings.Join(r.FunctionOutputs(), "\n"), "caller result") {
			return fakemodel.ResponsesReply{Items: []json.RawMessage{fakemodel.OutputText("got caller result")}}
		}
		if outputs := r.FunctionOutputs(); len(outputs) > 0 {
			t.Errorf("code runner output: %q", outputs)
			return fakemodel.ResponsesReply{Items: []json.RawMessage{fakemodel.OutputText("code runner failed")}}
		}
		for _, tool := range r.Tools {
			if strings.HasSuffix(tool, "_exec") {
				call := r.ToolCall("caller_exec", tool, map[string]string{"say": "hi"})
				if !bytes.Contains(call, []byte(`"type":"custom_tool_call"`)) {
					t.Errorf("code mode did not use its runner: %s", call)
				}
				return fakemodel.ResponsesReply{Items: []json.RawMessage{call}}
			}
		}
		return fakemodel.ResponsesReply{Items: []json.RawMessage{fakemodel.OutputText("caller exec was lost")}}
	})
	target, _ := url.Parse(model.URL())
	proxy := httputil.NewSingleHostReverseProxy(target)
	a := realAgentWithModel(t, proxy.ServeHTTP)
	models, err := a.Models(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var picked string
	for _, m := range models {
		if m.Id != "" {
			picked = m.Id
			break
		}
	}
	if picked == "" {
		t.Fatal("no concrete model")
	}
	turn := &apppb.BridgeTurn{Conversation: "code-mode", Model: picked, Tools: []*apppb.BridgeTool{{Name: "exec", Description: "Caller exec", Schema: `{"type":"object","properties":{"say":{"type":"string"}}}`}}, Items: []*apppb.BridgeItem{bridgeUser("use the caller exec")}}
	first := engineServeWithProvider(t, a, "caller", turn, nil)
	if len(first.calls) != 1 || first.calls[0].Name != "exec" || first.calls[0].Arguments != `{"say":"hi"}` {
		t.Fatalf("caller exec: %+v", first)
	}
	turn.Items = append(turn.Items, bridgeCall(first.calls[0]), bridgeResult(first.calls[0].Id, "caller result"))
	second := engineServeWithProvider(t, a, "caller", turn, nil)
	if second.text != "got caller result" {
		t.Fatalf("caller result: %+v", second)
	}
}
