//go:build codexreal

package codex

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Bowl42/vandra/internal/app"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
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
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	var got engineRequest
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
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var got engineAnswer
	first := true
	err := a.Serve(ctx, app.BridgeCaller{Node: "node-a", Session: session}, nil, turn, func(e *apppb.BridgeEvent) error {
		if first {
			if _, ok := e.GetKind().(*apppb.BridgeEvent_Model); !ok || e.GetModel() != "fake-model" {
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
