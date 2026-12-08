//go:build bridgereal

package claude

import (
	"slices"
	"strings"
	"testing"

	"github.com/Bowl42/vandra/internal/app/internal/fakemodel"
	"github.com/Bowl42/vandra/internal/apppb"
)

// Compare the whole cached history, including assistant blocks and tool
// results, when a later request forks or its live process was evicted.
func TestRealEngineCacheHistory(t *testing.T) {
	for _, images := range []bool{false, true} {
		name := "text"
		if images {
			name = "images"
		}
		t.Run(name, func(t *testing.T) { cacheHistory(t, images) })
	}
}

func cacheHistory(t *testing.T, images bool) {
	model := fakemodel.NewAnthropic(t, func(r fakemodel.AnthropicRequest) fakemodel.AnthropicReply {
		if len(r.ToolResults()) == 0 && strings.Contains(r.LastUserText(), "use the tool") {
			return fakemodel.AnthropicReply{Blocks: []fakemodel.Block{fakemodel.Thinking("plan"), fakemodel.Text("calling"), fakemodel.ToolUse("toolu_01", "echo", map[string]any{"say": "hi"})}}
		}
		return fakemodel.AnthropicReply{Blocks: []fakemodel.Block{fakemodel.Thinking("thought"), fakemodel.Text("ok")}}
	})
	a := newRealEngine(t, model.URL())
	turn := func(items []*apppb.BridgeItem) answer {
		return serve(t, a, &apppb.BridgeTurn{Conversation: "c", System: "BRIDGE_SYSTEM", Model: "claude-fake", Tools: echoTool, Items: items})
	}
	items := []*apppb.BridgeItem{user("CACHE_HISTORY first"), user("<system-reminder>synthetic reminder</system-reminder>")}
	if images {
		items = append(items, &apppb.BridgeItem{Kind: &apppb.BridgeItem_Image{Image: &apppb.BridgeImage{MediaType: "image/png", Data: syntheticPNG}}})
	}
	turn(items)
	items = append(items, thinking("thought", "sig"), assistant("ok"), user("please use the tool"))
	called := turn(items)
	c := called.calls[0]
	items = append(items, thinking("plan", "sig"), assistant("calling"), call(c), result(c.GetId(), "echoed"), user("<system-reminder>result reminder</system-reminder>"))
	turn(items)
	items = append(items, thinking("thought", "sig"), assistant("ok"), user("next"))
	turn(items)
	live := modelReads(t, model, "CACHE_HISTORY")
	if len(live) != 4 {
		t.Fatalf("%d live requests", len(live))
	}
	for _, mode := range []string{"fork", "eviction"} {
		t.Run(mode, func(t *testing.T) {
			if mode == "eviction" {
				key := runKey(callerA, &apppb.BridgeTurn{Conversation: "c"})
				a.bridgeRuns().Drop(func(r *run) bool { return r.claude != key })
				a.bridgeRuns().Max = 1
				serve(t, a, &apppb.BridgeTurn{Conversation: "evict", System: "BRIDGE_SYSTEM", Model: "claude-fake", Items: []*apppb.BridgeItem{user("another conversation")}})
			}
			fork := append(slices.Clone(items[:len(items)-1]), user("another last message"))
			turn(fork)
			reads := modelReads(t, model, "CACHE_HISTORY")
			got := reads[len(reads)-1]
			want := live[len(live)-1]
			if !goesOn(want, got, len(want.messages)-1) {
				t.Fatalf("cached prefix differs:\nlive system %s\nnew system %s\nlive messages %q\nnew messages %q", want.system, got.system, want.messages, got.messages)
			}
		})
	}
}
