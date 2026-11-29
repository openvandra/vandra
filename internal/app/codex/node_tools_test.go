package codex

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func TestNodeToolsAgreeLiveAndFromRollout(t *testing.T) {
	for _, tc := range []struct{ namespace, tool, nodeTool string }{
		{"vandra", "session_list", "session_list"},
		{"vandra", "session_send", "session_send"},
		{"vandra", "session_wait", "session_wait"},
		{"vandra", "session_start", "session_start"},
		{"vandra", "session_stop", "session_stop"},
		{"other", "ask", ""},
		{"vandra_other", "ask", ""},
		{"", "ask", ""},
	} {
		t.Run(tc.namespace+"/"+tc.tool, func(t *testing.T) {
			const input = `{"text":"hello","to":"session-b"}`
			for _, status := range []string{"inProgress", "completed", "failed"} {
				raw := fmt.Sprintf(`{"type":"dynamicToolCall","id":"call","namespace":%q,"tool":%q,"arguments":%s,"status":%q}`, tc.namespace, tc.tool, input, status)
				var live liveItem
				if err := json.Unmarshal([]byte(raw), &live); err != nil {
					t.Fatal(err)
				}
				rollout := fmt.Sprintf(`{"type":"DynamicToolCall","id":"call","namespace":%q,"tool":%q,"arguments":%s,"status":%q}`, tc.namespace, tc.tool, input, strings.ReplaceAll(status, "inProgress", "in_progress"))
				history, err := (&Agent{}).Project([]byte(completedLine(rollout)))
				items := live.items()
				if err != nil || len(items) == 0 || len(items) != len(history) {
					t.Fatalf("live %v, history %v, %v", items, history, err)
				}
				for i := range items {
					if !proto.Equal(items[i], history[i]) {
						t.Fatalf("live %v differs from rollout %v", items[i], history[i])
					}
				}
				c := items[0].GetToolCall()
				name := tc.tool
				if tc.namespace != "" {
					name = "mcp__" + tc.namespace + "__" + tc.tool
				}
				if c.GetTool() != name || c.GetNodeTool() != tc.nodeTool || c.GetInput() != input || c.GetTitle() != tc.tool || c.GetKind() != apppb.ToolKind_TOOL_KIND_UNSPECIFIED {
					t.Fatalf("call %v", c)
				}
			}
		})
	}
}
