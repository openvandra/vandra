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
	for _, tc := range []struct {
		name, model, system string
		images              bool
	}{
		{"basic", "claude-fake", "BRIDGE_SYSTEM", false},
		{"opus", "opus", "BRIDGE_SYSTEM", true},
		{"fable", "claude-fable-5-2[1m]", "BRIDGE_SYSTEM", true},
		{"sdk", "claude-opus-5-5", sdkLine + "\n\nBRIDGE_SYSTEM", true},
	} {
		t.Run(tc.name, func(t *testing.T) { cacheHistory(t, tc.images, tc.system, tc.model) })
	}
}

func cacheHistory(t *testing.T, images bool, system, modelName string) {
	model := fakemodel.NewAnthropic(t, func(r fakemodel.AnthropicRequest) fakemodel.AnthropicReply {
		if len(r.ToolResults()) == 0 && strings.Contains(r.LastUserText(), "use the tool") {
			return fakemodel.AnthropicReply{Blocks: []fakemodel.Block{fakemodel.Thinking("plan"), fakemodel.Text("calling"), fakemodel.ToolUse("toolu_01", "echo", map[string]any{"say": "hi"}), fakemodel.ToolUse("toolu_02", "echo", map[string]any{"say": "again"})}}
		}
		return fakemodel.AnthropicReply{Blocks: []fakemodel.Block{fakemodel.Thinking("thought"), fakemodel.Text("ok")}}
	})
	a := newRealEngine(t, model.URL())
	turn := func(items []*apppb.BridgeItem) answer {
		return serve(t, a, &apppb.BridgeTurn{Conversation: "c", System: system, Model: modelName, Tools: echoTool, Items: items})
	}
	items := []*apppb.BridgeItem{user("CACHE_HISTORY first\n" + strings.Repeat("synthetic history content. ", 12000)), user("<system-reminder>synthetic reminder</system-reminder>")}
	if images {
		items = append(items, &apppb.BridgeItem{Kind: &apppb.BridgeItem_Image{Image: &apppb.BridgeImage{MediaType: "image/png", Data: syntheticPNG}}})
	}
	turn(items)
	items = append(items, thinking("thought", "sig"), assistant("ok"), user("please use the tool"))
	called := turn(items)
	if len(called.calls) != 2 {
		t.Fatalf("calls: %v", called.calls)
	}
	c := called.calls[0]
	second := result(called.calls[1].GetId(), `[{"type":"text","text":"synthetic array result"}]`)
	if images {
		second.GetResult().Images = []*apppb.BridgeImage{{MediaType: "image/png", Data: syntheticPNG}}
	}
	items = append(items, thinking("plan", "sig"), assistant("calling"), call(c), call(called.calls[1]), second, result(c.GetId(), "echoed"), user("<system-reminder>result reminder</system-reminder>"))
	turn(items)
	items = append(items, thinking("thought", "sig"), assistant("ok"), user("next"))
	turn(items)
	live := modelReads(t, model, "CACHE_HISTORY")
	for _, read := range live {
		t.Logf("model=%s total_tokens_reminder=%v", read.model, strings.Contains(strings.Join(read.messages, ""), "total_tokens"))
	}
	if len(live) != 4 {
		t.Fatalf("%d live requests", len(live))
	}
	for _, mode := range []string{"fork", "eviction", "restart"} {
		t.Run(mode, func(t *testing.T) {
			if mode == "eviction" {
				key := runKey(callerA, &apppb.BridgeTurn{Conversation: "c"})
				a.bridgeRuns().Drop("test", func(r *run) bool { return r.claude != key })
				a.bridgeRuns().Max = 1
				serve(t, a, &apppb.BridgeTurn{Conversation: "evict", System: system, Model: modelName, Items: []*apppb.BridgeItem{user("another conversation")}})
			}
			if mode == "restart" {
				a.Close()
				a = &Agent{Command: a.Command, Projects: a.Projects, Engine: a.Engine}
				t.Cleanup(a.Close)
			}
			fork := append(slices.Clone(items[:len(items)-1]), user("another last message"))
			turn(fork)

			reads := modelReads(t, model, "CACHE_HISTORY")
			got := reads[len(reads)-1]
			want := live[len(live)-1]
			assertCachedPrefix(t, want, got, len(want.messages)-1)
		})
	}
}

// Report the first differing field without dumping a long conversation.
func assertCachedPrefix(t *testing.T, want, got modelRead, n int) {
	t.Helper()
	for _, field := range []struct{ name, want, got string }{
		{"system", want.system, got.system}, {"tools", want.tools, got.tools},
		{"thinking", want.thinking, got.thinking}, {"model", want.model, got.model},
	} {
		if field.want != field.got {
			t.Fatalf("%s differs: live %.500s; rebuilt %.500s", field.name, field.want, field.got)
		}
	}
	if len(got.messages) < n {
		t.Fatalf("rebuilt has %d messages, want prefix of %d", len(got.messages), n)
	}
	for i := range n {
		if want.messages[i] == got.messages[i] {
			continue
		}
		offset := 0
		for offset < len(want.messages[i]) && offset < len(got.messages[i]) && want.messages[i][offset] == got.messages[i][offset] {
			offset++
		}
		start := max(0, offset-80)
		t.Fatalf("message %d differs at byte %d: live %.500s; rebuilt %.500s", i, offset, want.messages[i][start:], got.messages[i][start:])
	}
}
