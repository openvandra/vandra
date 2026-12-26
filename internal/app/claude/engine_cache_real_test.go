//go:build bridgereal

package claude

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/openvandra/vandra/internal/app/internal/fakemodel"
	"github.com/openvandra/vandra/internal/apppb"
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

// Genuine mid-turn user steering beside tool results stays outside tool_result
// (while system reminders fold onto the last tool result) and matches the live
// prompt prefix byte for byte when rebuilt from history.
func TestRealEngineCacheHistorySteering(t *testing.T) {
	for _, tc := range []struct {
		name, model, system string
		images              bool
	}{
		{"fable", "claude-fable-5-2[1m]", "BRIDGE_SYSTEM", true},
		{"opus", "opus", "BRIDGE_SYSTEM", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			model := fakemodel.NewAnthropic(t, func(r fakemodel.AnthropicRequest) fakemodel.AnthropicReply {
				if len(r.ToolResults()) == 0 && strings.Contains(r.LastUserText(), "use the tool") {
					return fakemodel.AnthropicReply{Blocks: []fakemodel.Block{
						fakemodel.Thinking("plan"),
						fakemodel.Text("calling"),
						fakemodel.ToolUse("toolu_01", "echo", map[string]any{"say": "hi"}),
						fakemodel.ToolUse("toolu_02", "echo", map[string]any{"say": "again"}),
					}}
				}
				return fakemodel.AnthropicReply{Blocks: []fakemodel.Block{fakemodel.Thinking("thought"), fakemodel.Text("ok")}}
			})
			a := newRealEngine(t, model.URL())
			turn := func(items []*apppb.BridgeItem) answer {
				return serve(t, a, &apppb.BridgeTurn{Conversation: "c", System: tc.system, Model: tc.model, Tools: echoTool, Items: items})
			}
			items := []*apppb.BridgeItem{user("CACHE_STEER please use the tool")}
			called := turn(items)
			if len(called.calls) != 2 {
				t.Fatalf("calls: %v", called.calls)
			}
			c1, c2 := called.calls[0], called.calls[1]
			items = append(items,
				thinking("plan", "sig"),
				assistant("calling"),
				call(c1),
				call(c2),
				result(c2.GetId(), "second out"),
				result(c1.GetId(), "first out"),
				user("<system-reminder>result reminder</system-reminder>"),
				user("Please also include MANGO_777"),
			)
			if tc.images {
				items = append(items, &apppb.BridgeItem{Kind: &apppb.BridgeItem_Image{Image: &apppb.BridgeImage{MediaType: "image/png", Data: syntheticPNG}}})
			}
			turn(items)

			// Verify live Claude Code kept human steering outside tool_result
			// and did not wrap the system reminder as a mid-turn user message.
			liveReqs := requestsWith(model, "CACHE_STEER")
			if len(liveReqs) != 2 {
				t.Fatalf("%d live requests after tool results, want 2", len(liveReqs))
			}
			var payload struct {
				Messages []struct {
					Role    string          `json:"role"`
					Content json.RawMessage `json:"content"`
				} `json:"messages"`
			}
			if err := json.Unmarshal(liveReqs[1].Body, &payload); err != nil {
				t.Fatal(err)
			}
			var toolTexts, steerTexts []string
			toolImages, steerImages := 0, 0
			for _, m := range payload.Messages[3:] {
				var blocks []struct {
					Type    string `json:"type"`
					Text    string `json:"text"`
					Content []struct {
						Type string `json:"type"`
						Text string `json:"text"`
					} `json:"content"`
				}
				if err := json.Unmarshal(m.Content, &blocks); err != nil {
					t.Fatal(err)
				}
				for _, b := range blocks {
					switch b.Type {
					case "tool_result":
						for _, inner := range b.Content {
							switch inner.Type {
							case "text":
								toolTexts = append(toolTexts, inner.Text)
							case "image":
								toolImages++
							}
						}
					case "text":
						steerTexts = append(steerTexts, b.Text)
					case "image":
						steerImages++
					}
				}
			}
			allTool, allSteer := strings.Join(toolTexts, "\n"), strings.Join(steerTexts, "\n")
			if strings.Contains(allTool, "MANGO_777") || toolImages != 0 {
				t.Fatalf("user steering leaked into tool_result: text=%q images=%d", allTool, toolImages)
			}
			if !strings.Contains(allSteer, "MANGO_777") || (tc.images && steerImages != 1) {
				t.Fatalf("user steering missing outside tool_result: text=%q images=%d", allSteer, steerImages)
			}
			if !strings.Contains(allTool, "result reminder") || strings.Contains(allSteer, "result reminder") {
				t.Fatalf("system reminder misplaced: tool=%q steer=%q", allTool, allSteer)
			}

			items = append(items, thinking("thought", "sig"), assistant("ok"), user("next"))
			turn(items)
			live := modelReads(t, model, "CACHE_STEER")
			want := live[len(live)-1]

			for _, mode := range []string{"fork", "eviction", "restart"} {
				t.Run(mode, func(t *testing.T) {
					if mode == "eviction" {
						key := runKey(callerA, &apppb.BridgeTurn{Conversation: "c"})
						a.bridgeRuns().Drop("test", func(r *run) bool { return r.claude != key })
						a.bridgeRuns().Max = 1
						serve(t, a, &apppb.BridgeTurn{Conversation: "evict", System: tc.system, Model: tc.model, Items: []*apppb.BridgeItem{user("another conversation")}})
					}
					if mode == "restart" {
						a.Close()
						a = &Agent{Command: a.Command, Projects: a.Projects, Engine: a.Engine}
						t.Cleanup(a.Close)
					}
					fork := append(slices.Clone(items[:len(items)-1]), user("another last message"))
					turn(fork)

					reads := modelReads(t, model, "CACHE_STEER")
					got := reads[len(reads)-1]
					assertCachedPrefix(t, want, got, len(want.messages)-1)
				})
			}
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
