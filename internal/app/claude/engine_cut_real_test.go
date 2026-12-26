//go:build bridgereal

package claude

import (
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/openvandra/vandra/internal/app/internal/fakemodel"
	"github.com/openvandra/vandra/internal/apppb"
)

// A model stream lost after only reasoning, Claude Code's retries spent:
// the requester's retry goes on in the same Claude Code, which reads what
// it read before, the partial answer dropped, the note beside the results.
func TestRealEngineRetriesACutAnswerInTheSameRun(t *testing.T) {
	var asked atomic.Int32
	model := fakemodel.NewAnthropic(t, func(r fakemodel.AnthropicRequest) fakemodel.AnthropicReply {
		if !strings.Contains(string(r.Body), "CUT_HISTORY") {
			return fakemodel.AnthropicReply{Blocks: []fakemodel.Block{fakemodel.Text("x")}}
		}
		switch asked.Add(1) {
		case 1:
			return fakemodel.AnthropicReply{Blocks: []fakemodel.Block{fakemodel.Thinking("plan"), fakemodel.ToolUse("toolu_1", "echo", map[string]any{"say": "hi"})}}
		case 2:
			return fakemodel.AnthropicReply{Blocks: []fakemodel.Block{fakemodel.Thinking("partial")}, Cut: true}
		}
		return fakemodel.AnthropicReply{Blocks: []fakemodel.Block{fakemodel.Text("done")}}
	})
	a := nativeRealEngine(t, model.URL())
	t.Setenv("CLAUDE_CODE_MAX_RETRIES", "0")
	turn := &apppb.BridgeTurn{Conversation: "cut", System: "BRIDGE_SYSTEM", Model: "claude-fake", Tools: echoTool, Items: []*apppb.BridgeItem{user("CUT_HISTORY go")}}
	got := nativeServe(t, a, callerA, turn)
	if len(got.calls) != 1 {
		t.Fatalf("first answer: %+v", got)
	}
	turn.Items = append(turn.Items, thinking("plan", "sig"), call(got.calls[0]), result(got.calls[0].GetId(), "hi back"))
	if got := nativeServe(t, a, callerA, turn); got.err == nil {
		t.Fatalf("cut answer: %+v", got)
	}
	turn.Items = append(turn.Items, user("Your response above was cut off."))
	if got := nativeServe(t, a, callerA, turn); got.text != "done" {
		t.Fatalf("retry: %+v", got)
	}
	reads := modelReads(t, model, "CUT_HISTORY")
	if len(reads) != 3 {
		t.Fatalf("%d model requests", len(reads))
	}
	cut, retry := reads[1], reads[2]
	n := len(cut.messages)
	if retry.system != cut.system || retry.tools != cut.tools || len(retry.messages) != n ||
		!slices.Equal(retry.messages[:n-1], cut.messages[:n-1]) ||
		!strings.HasPrefix(retry.messages[n-1], strings.TrimSuffix(cut.messages[n-1], "]")) ||
		!strings.Contains(retry.messages[n-1], "cut off") {
		t.Fatalf("retry did not read on from the cut request:\n%q\n%q", cut.messages, retry.messages)
	}
}
