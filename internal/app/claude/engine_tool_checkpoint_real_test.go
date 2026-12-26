//go:build bridgereal

package claude

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/openvandra/vandra/internal/app/internal/fakemodel"
	"github.com/openvandra/vandra/internal/apppb"
)

// A run closed while waiting on its calls' results resumes its own
// session from the checkpoint taken at the calls, given their results:
// the model reads on from what it read, where results of other calls or
// an edited history start anew.
func TestRealEngineResumesACheckpointWaitingOnCalls(t *testing.T) {
	var asked atomic.Int32
	model := fakemodel.NewAnthropic(t, func(r fakemodel.AnthropicRequest) fakemodel.AnthropicReply {
		if !strings.Contains(string(r.Body), "TOOL_CHECKPOINT") {
			return fakemodel.AnthropicReply{Blocks: []fakemodel.Block{fakemodel.Text("x")}}
		}
		if !strings.Contains(string(r.Body), "hi back") {
			n := asked.Add(1)
			return fakemodel.AnthropicReply{Blocks: []fakemodel.Block{fakemodel.Thinking("plan"), fakemodel.ToolUse("toolu_"+string(rune('a'+n)), "echo", map[string]any{"say": "hi"})}}
		}
		return fakemodel.AnthropicReply{Blocks: []fakemodel.Block{fakemodel.Text("done")}}
	})
	a := nativeRealEngine(t, model.URL())
	a.Vault = t.TempDir()
	turn := &apppb.BridgeTurn{Conversation: "tool-checkpoint", System: "BRIDGE_SYSTEM", Model: "claude-fake", Tools: echoTool, Items: []*apppb.BridgeItem{user("TOOL_CHECKPOINT go")}}
	got := nativeServe(t, a, callerA, turn)
	if len(got.calls) != 1 || got.native == nil {
		t.Fatalf("no checkpoint at the call: %+v", got)
	}
	var bound nativeBinding
	if err := json.Unmarshal(got.native.Binding, &bound); err != nil || bound.Stop != apppb.BridgeStopReason_BRIDGE_STOP_REASON_TOOL {
		t.Fatalf("binding: %+v %v", bound, err)
	}
	waiting := modelReads(t, model, "TOOL_CHECKPOINT")[0]
	a.Close()
	turn.Items = append(turn.Items, thinking("plan", "sig"), call(got.calls[0]))
	resumed := func(root string, results ...*apppb.BridgeItem) answer {
		b := &Agent{Command: a.Command, Projects: a.Projects, Engine: root, Vault: a.Vault}
		setNativeAccount(b, "synthetic@example.invalid")
		t.Cleanup(b.Close)
		next := &apppb.BridgeTurn{Conversation: turn.Conversation, System: turn.System, Model: turn.Model, Tools: turn.Tools, Native: turn.Native,
			Items: append(append([]*apppb.BridgeItem(nil), turn.Items...), results...)}
		got := serveAs(t, b, callerA, next)
		b.Close()
		return got
	}
	// Results of another call must not resume this session. Its ID
	// appears in the request metadata even without the private path.
	resumed(a.Engine, result("toolu_other", "hi back"))
	if reads := modelReads(t, model, bound.ID); len(reads) != 1 {
		t.Fatalf("results of other calls resumed the checkpoint: %d model requests", len(reads))
	}
	for _, root := range []string{a.Engine, filepath.Join(t.TempDir(), "moved")} {
		reply := resumed(root, result(got.calls[0].GetId(), "hi back"))
		if reply.text != "done" || !bytes.HasPrefix(reply.native.GetData(), got.native.Data) {
			t.Fatal("lost the pending checkpoint or its result")
		}
		reads := modelReads(t, model, "TOOL_CHECKPOINT")
		next := reads[len(reads)-1]
		text := next.system + strings.Join(next.messages, "\n")
		if strings.Contains(text, a.Engine) || strings.Contains(text, root) || strings.Contains(text, "Environment update") {
			t.Error("tool continuation exposed the old or new engine environment")
		}
		assertCachedPrefix(t, waiting, next, len(waiting.messages))
		// The result is recorded as the call's, as a live run gives it.
		if n := len(waiting.messages); len(next.messages) <= n+1 || !strings.Contains(next.messages[n+1], `"tool_use_id":"`+bound.State.Pending[0]+`"`) ||
			!strings.Contains(next.messages[n+1], "hi back") {
			t.Fatalf("result not recorded as the call's: %q", next.messages)
		}
	}
}
