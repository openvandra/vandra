package claude

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"

	"github.com/openvandra/vandra/internal/app"
)

func TestMCPConcurrentCallsAreBounded(t *testing.T) {
	h := newHarness(t)
	h.ref.Tools = nodeTools()
	r := &recorder{h: h, call: func(c context.Context, _ string, _ json.RawMessage) (string, error) {
		<-c.Done()
		return "", c.Err()
	}}
	if err := h.agent.Turn(ctx(t), h.ref, app.Prompt{Text: "mcp-limit"}, r); err != nil {
		t.Fatal(err)
	}
	if len(r.calls) != maxMCPCalls {
		t.Fatalf("ran %d calls", len(r.calls))
	}
	for _, c := range r.calls {
		if !c.cancelled {
			t.Fatal("call was not cancelled")
		}
	}
	replies := h.mcpReplies("mcp-limit-")
	if len(replies) != maxMCPCalls+1 || !reflect.DeepEqual(replies[0].Result, mcpResult("too many tool calls under way", true)) {
		t.Fatalf("limit replies: %+v", replies)
	}
}
