package fakeagent

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/Bowl42/vandra/internal/app"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"google.golang.org/protobuf/proto"
)

type callOutput struct {
	liveFunc
	tool, args string
}

func (o *callOutput) Call(_ context.Context, tool string, args json.RawMessage) (string, error) {
	o.tool, o.args = tool, string(args)
	return `{"status":"delivered","reply":"hello"}`, nil
}

func TestNodeToolsAgreeLiveAndFromHistory(t *testing.T) {
	for _, tool := range []string{"session_list", "session_send", "session_wait", "session_start", "session_stop"} {
		t.Run(tool, func(t *testing.T) {
			a := Agent{Dir: t.TempDir()}
			const input = `{"to":"session-b", "text":"hello"}`
			var live []*apppb.Item
			out := &callOutput{liveFunc: func(l app.Live) error {
				if l.Item.GetToolCall() != nil || l.Item.GetToolResult() != nil {
					live = append(live, l.Item)
				}
				return nil
			}}
			err := a.Turn(context.Background(), session, app.Prompt{Text: CallPrefix + tool + " " + input}, out)
			if err != nil {
				t.Fatal(err)
			}
			if len(live) != 2 {
				t.Fatalf("live %v", live)
			}
			if out.tool != tool || out.args != input {
				t.Fatalf("called %s with %s", out.tool, out.args)
			}
			c := live[0].GetToolCall()
			if c.GetNodeTool() != tool || c.GetTool() != tool || c.GetTitle() != tool || c.GetInput() != input || c.GetKind() != apppb.ToolKind_TOOL_KIND_UNSPECIFIED {
				t.Fatalf("call %v", c)
			}
			if r := live[1].GetToolResult(); r.GetCallId() != c.GetCallId() || r.GetOutput() != `{"status":"delivered","reply":"hello"}` {
				t.Fatalf("result %v", r)
			}
			b, err := os.ReadFile(a.TranscriptPath(session))
			if err != nil {
				t.Fatal(err)
			}
			var history []*apppb.Item
			for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
				items, err := a.Project([]byte(line))
				if err != nil {
					t.Fatal(err)
				}
				history = append(history, items...)
			}
			if !proto.Equal(live[0], history[1]) || !proto.Equal(live[1], history[2]) {
				t.Fatalf("history %v differs from live %v", history, live)
			}
			if got := history[3].GetAgent().GetText(); got != "Called "+tool+"." {
				t.Fatalf("reply %q", got)
			}
		})
	}
}

func TestShellToolsAreNotNodeTools(t *testing.T) {
	for _, prompt := range []string{RunPrefix + "ask", RunPrefix + `mcp__other__ask {}`, DelegatePrefix + "ask"} {
		a := Agent{Dir: t.TempDir()}
		err := a.Turn(context.Background(), session, app.Prompt{Text: prompt}, liveFunc(func(l app.Live) error {
			if c := l.Item.GetToolCall(); c != nil && c.GetNodeTool() != "" {
				t.Fatalf("non-Node call %v", c)
			}
			return nil
		}))
		if err != nil {
			t.Fatal(err)
		}
	}
}
