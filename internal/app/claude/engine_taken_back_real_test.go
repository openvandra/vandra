//go:build bridgereal

package claude

import (
	"encoding/json"
	"testing"

	"github.com/Bowl42/vandra/internal/app/internal/fakemodel"
	"github.com/Bowl42/vandra/internal/apppb"
)

// A request whose last answer never reached the requester comes again,
// as it was or followed by another (as /compact's), the answer missing:
// the thread's own session goes on from before that answer, its model
// reading what it read then, rather than being rebuilt from history.
func TestRealEngineTakesARunBackToBeforeAnAnswerNotKept(t *testing.T) {
	for _, after := range []string{"", "Summarize the conversation so far."} {
		name := "resend"
		if after != "" {
			name = "compact"
		}
		t.Run(name, func(t *testing.T) {
			model := fakemodel.NewAnthropic(t, func(fakemodel.AnthropicRequest) fakemodel.AnthropicReply {
				return fakemodel.AnthropicReply{Blocks: []fakemodel.Block{fakemodel.Thinking("think"), fakemodel.Text("ok")}}
			})
			a := nativeRealEngine(t, model.URL())
			turn := &apppb.BridgeTurn{Conversation: "taken-back", System: "BRIDGE_SYSTEM", Model: "claude-fake", Items: []*apppb.BridgeItem{user("TAKEN_BACK first")}}
			nativeServe(t, a, callerA, turn)
			session := func() string {
				var b nativeBinding
				if turn.Native == nil || json.Unmarshal(turn.Native.Binding, &b) != nil {
					t.Fatal("no checkpoint")
				}
				return b.ID
			}
			first := session()
			turn.Items = append(turn.Items, thinking("think", "sig"), assistant("ok"), user("second"))
			// Answered, but not kept: the requester holds the checkpoint
			// before it and asks the same again.
			kept := turn.Native
			serveAs(t, a, callerA, turn)
			asked := modelReads(t, model, "TAKEN_BACK")
			before := asked[len(asked)-1]
			turn.Native = kept
			if after != "" {
				turn.Items = append(turn.Items, user(after))
			}
			if got := nativeServe(t, a, callerA, turn); got.text != "ok" {
				t.Fatalf("answer: %+v", got)
			}
			if session() != first {
				t.Fatal("the request was answered by a session rebuilt from history")
			}
			reads := modelReads(t, model, "TAKEN_BACK")
			again := reads[len(reads)-1]
			// What the request added was its last message; the compaction
			// prompt joins it.
			assertCachedPrefix(t, before, again, len(before.messages)-1)
			if after == "" && len(again.messages) != len(before.messages) {
				t.Fatalf("the resend read %d messages, the request %d", len(again.messages), len(before.messages))
			}
		})
	}
}
