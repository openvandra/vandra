//go:build bridgereal

package app_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/claude"
	"github.com/openvandra/vandra/internal/app/internal/fakemodel"
	"github.com/openvandra/vandra/internal/apppb"
)

func TestRealSubagentRetriesThinkingOnlyAnswer(t *testing.T) {
	var sequence atomic.Int32
	model := fakemodel.NewAnthropic(t, func(fakemodel.AnthropicRequest) fakemodel.AnthropicReply {
		switch sequence.Add(1) {
		case 1:
			return fakemodel.AnthropicReply{Blocks: []fakemodel.Block{fakemodel.ToolUse("call_one", "echo", map[string]any{})}}
		case 2:
			return fakemodel.AnthropicReply{Blocks: []fakemodel.Block{fakemodel.Thinking("")}}
		case 3:
			return fakemodel.AnthropicReply{Blocks: []fakemodel.Block{fakemodel.ToolUse("call_two", "echo", map[string]any{})}}
		default:
			return fakemodel.AnthropicReply{Blocks: []fakemodel.Block{fakemodel.Text("done")}}
		}
	})
	home := t.TempDir()
	for k, v := range map[string]string{"HOME": home, "CLAUDE_CONFIG_DIR": filepath.Join(home, ".claude"), "ANTHROPIC_BASE_URL": model.URL(), "ANTHROPIC_API_KEY": "synthetic-key", "ANTHROPIC_MODEL": "claude-fake", "ANTHROPIC_SMALL_FAST_MODEL": "claude-fake", "DISABLE_AUTOUPDATER": "1", "DISABLE_TELEMETRY": "1", "DISABLE_ERROR_REPORTING": "1"} {
		t.Setenv(k, v)
	}
	engine := &claude.Agent{Command: "claude", Projects: filepath.Join(home, ".claude", "projects"), Engine: filepath.Join(home, "engine")}
	t.Cleanup(engine.Close)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if err != nil {
			t.Error(err)
			return
		}
		app.RealMessages(w, r, body, func(ctx context.Context, turn *apppb.BridgeTurn, send func(*apppb.BridgeEvent) error) error {
			return engine.Serve(ctx, app.BridgeCaller{Node: "synthetic-node", Session: "synthetic-parent"}, nil, turn, send)
		})
	}))
	defer server.Close()
	messages := []any{map[string]any{"role": "user", "content": "SYNTHETIC_SUBAGENT task"}}
	ask := func() []any {
		body, _ := json.Marshal(map[string]any{"model": "claude-fake", "max_tokens": 32000, "thinking": map[string]any{"type": "adaptive", "display": "updates"}, "output_config": map[string]any{"effort": "high"}, "metadata": map[string]any{"user_id": `{"session_id":"synthetic-parent"}`}, "system": []any{map[string]any{"type": "text", "text": "Synthetic background job."}}, "tools": []any{map[string]any{"name": "echo", "input_schema": map[string]any{"type": "object"}}}, "messages": messages})
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, "POST", server.URL+"/v1/messages", bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var out struct{ Content []any }
		if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
			t.Fatal(err)
		}
		if res.StatusCode != http.StatusOK || len(out.Content) == 0 {
			t.Fatalf("response: %d %+v", res.StatusCode, out)
		}
		return out.Content
	}
	content := ask()
	messages = append(messages, map[string]any{"role": "assistant", "content": content})
	tail := []any{map[string]any{"type": "tool_result", "tool_use_id": "call_one", "content": "synthetic result"}}
	messages = append(messages, map[string]any{"role": "user", "content": tail})
	content = ask() // The thinking-only answer is retried within this call.
	messages = append(messages, map[string]any{"role": "assistant", "content": content}, map[string]any{"role": "user", "content": []any{map[string]any{"type": "tool_result", "tool_use_id": "call_two", "content": "another result"}}})
	ask()
	var previous []string
	session := ""
	for _, r := range model.Requests() {
		if !bytes.Contains(r.Body, []byte("SYNTHETIC_SUBAGENT")) {
			continue
		}
		id := r.Header.Get("x-claude-code-session-id")
		if session != "" && id != session {
			t.Fatal("linear subagent switched engine runs")
		}
		session = id
		var body map[string]any
		if err := json.Unmarshal(r.Body, &body); err != nil {
			t.Fatal(err)
		}
		blocks := blocksOf(body["messages"])
		if len(blocks) < len(previous) || !slices.Equal(previous, blocks[:len(previous)]) {
			t.Fatal("linear subagent changed cached message prefix")
		}
		previous = blocks
	}
	if sequence.Load() != 4 {
		t.Fatalf("%d model requests", sequence.Load())
	}
}
