package claude

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/Bowl42/vandra/internal/app"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func TestNodeToolsAgreeLiveAndFromHistory(t *testing.T) {
	for _, tc := range []struct{ tool, nodeTool string }{
		{"mcp__vandra__session_list", "session_list"},
		{"mcp__vandra__session_send", "session_send"},
		{"mcp__vandra__session_wait", "session_wait"},
		{"mcp__vandra__session_start", "session_start"},
		{"mcp__vandra__session_stop", "session_stop"},
		{"mcp__other__ask", ""},
		{"mcp__vandra_other__ask", ""},
		{"ask", ""},
		{"Bash", ""},
	} {
		t.Run(tc.tool, func(t *testing.T) {
			const input = `{"to":"session-b","text":"hello"}`
			line := fmt.Sprintf(`{"type":"assistant","uuid":"a","message":{"id":"m","content":[{"type":"tool_use","id":"call","name":%q,"input":%s}]}}`, tc.tool, input)
			var f frame
			if err := json.Unmarshal([]byte(line), &f); err != nil {
				t.Fatal(err)
			}
			var live []*apppb.Item
			turn := turn{frames: make(map[string]int), out: &recorder{live: func(l app.Live) {
				live = append(live, l.Item)
			}}}
			if err := turn.finished(f); err != nil {
				t.Fatal(err)
			}
			history, err := (&Agent{}).Project([]byte(line))
			if err != nil || len(live) != 1 || len(history) != 1 {
				t.Fatalf("live %v, history %v, %v", live, history, err)
			}
			if !proto.Equal(live[0], history[0]) {
				t.Fatalf("live %v differs from history %v", live[0], history[0])
			}
			c := live[0].GetToolCall()
			if c.GetNodeTool() != tc.nodeTool || c.GetInput() != input || c.GetTool() != tc.tool {
				t.Fatalf("call %v", c)
			}
			if tc.nodeTool != "" && c.GetTitle() != tc.nodeTool {
				t.Fatalf("title %q", c.GetTitle())
			}
		})
	}
}
