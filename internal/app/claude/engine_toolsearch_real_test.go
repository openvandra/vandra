//go:build bridgereal

package claude

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Bowl42/modelwire/dialect"
	"github.com/Bowl42/modelwire/dialect/anthropic"
	"github.com/openvandra/vandra/internal/app/internal/bridgewire"
	"github.com/openvandra/vandra/internal/app/internal/fakemodel"
	"github.com/openvandra/vandra/internal/apppb"
)

// A requester's Claude Code loading a deferred tool by its tool search
// goes on in the engine's run: the engine's Claude Code is offered the
// tool it loaded, and its model reads what it read before, then the
// tool's result, with no conversation told anew.
func TestRealEngineGoesOnInItsRunAsAToolSearchLoadsATool(t *testing.T) {
	engineModel := fakemodel.NewAnthropic(t, func(r fakemodel.AnthropicRequest) fakemodel.AnthropicReply {
		if bytes.Contains(r.Body, []byte("OTHER_OPENING")) {
			return fakemodel.AnthropicReply{Blocks: []fakemodel.Block{fakemodel.Text("ok")}}
		}
		// Once: told anew, the tool's result is in the conversation's text.
		if !bytes.Contains(r.Body, []byte("Loaded: Monitor")) {
			return fakemodel.AnthropicReply{Blocks: []fakemodel.Block{fakemodel.ToolUse("toolu_search", "mcp__vandra__ToolSearch", map[string]any{"query": "select:Monitor"})}}
		}
		return fakemodel.AnthropicReply{Blocks: []fakemodel.Block{fakemodel.Text("loaded")}}
	})
	a := newRealEngine(t, engineModel.URL())
	var last *apppb.BridgeTurn
	// What Vandra's front does with an Anthropic Messages request.
	front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/messages" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":[],"has_more":false,"first_id":null,"last_id":null}`))
			return
		}
		body, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(bytes.NewReader(body))
		in, err := anthropic.Messages.Inbound(r, dialect.WithBody(body))
		if err != nil {
			t.Error(err)
			return
		}
		req, _ := in.Decode()
		flat, _ := bridgewire.Flatten(req)
		turn, err := bridgewire.Turn(flat, anthropic.Messages.Name())
		if err != nil {
			t.Error(err)
			return
		}
		turn.Conversation = "c"
		bridgewire.Deferred(body, turn)
		last = turn
		out, _ := bridgewire.NewWriter(anthropic.Messages, w, req)
		if err := a.Serve(context.Background(), callerA, nil, turn, out.Send); err != nil {
			t.Error(err)
		}
	}))
	defer front.Close()
	// The requester its own machine, its tool search on.
	home := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	c := exec.CommandContext(ctx, "claude", "-p", "--allowedTools=ToolSearch", "--model", "claude-fable-5-2[1m]", "TOOL_SEARCH_TASK")
	c.Dir = t.TempDir()
	c.Env = append(os.Environ(), "HOME="+home, "CLAUDE_CONFIG_DIR="+filepath.Join(home, ".claude"), "ANTHROPIC_BASE_URL="+front.URL, "ENABLE_TOOL_SEARCH=true")
	out, err := c.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "loaded") {
		t.Fatalf("requester: %v: %s", err, out)
	}

	reads := modelReads(t, engineModel, "TOOL_SEARCH_TASK")
	if len(reads) != 2 {
		t.Fatalf("%d engine model requests", len(reads))
	}
	first, second := reads[0], reads[1]
	if strings.Contains(strings.Join(second.messages, "\n"), "conversation_so_far") ||
		len(second.messages) <= len(first.messages) || !slicesEqual(second.messages[:len(first.messages)], first.messages) {
		t.Fatalf("the engine's run did not go on:\n%q\n%q", first.messages, second.messages)
	}
	if strings.Contains(first.tools, `"Monitor"`) || !strings.Contains(second.tools, `"Monitor"`) || strings.Contains(second.tools, "DeferredToolPlaceholder") {
		t.Fatalf("tools offered: %s\nthen %s", first.tools, second.tools)
	}
	if !strings.Contains(second.messages[len(second.messages)-1], "Loaded: Monitor") {
		t.Fatalf("the tool search's result: %q", second.messages[len(second.messages)-1])
	}
	// Rebuilding after the deferred tools loaded preserves the cached prefix,
	// including the caller's ToolSearch result and the expanded tool list.
	a.closeAllRuns()
	// Prime an opening without Agent first: it must not be reused for
	// the caller whose tool list caused an agent-types attachment.
	serve(t, a, &apppb.BridgeTurn{Conversation: "other", System: last.GetSystem(), Model: last.GetModel(), Tools: echoTool,
		Items: []*apppb.BridgeItem{user("OTHER_OPENING"), assistant("ok"), user("continue")}})
	a.closeAllRuns()
	serve(t, a, last)
	rebuilt := modelReads(t, engineModel, "TOOL_SEARCH_TASK")
	if len(rebuilt) != 3 {
		t.Fatalf("%d requests after resume", len(rebuilt))
	}
	requester, err := filepath.EvalSymlinks(c.Dir)
	if err != nil {
		t.Fatal(err)
	}
	for i, read := range rebuilt {
		text := read.system + strings.Join(read.messages, "\n")
		if !strings.Contains(text, requester) || strings.Contains(text, a.Engine) {
			t.Errorf("request %d: missing requester directory or exposed engine directory", i)
		}
	}
	assertCachedPrefix(t, second, rebuilt[2], len(second.messages))

}

func slicesEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
