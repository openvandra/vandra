package app_test

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// A link an agent offered may carry a sign-in: a guest reading the
// transcript, a subagent's or following the live log is shown the call,
// not its link, however its agent names the call.
func TestAGuestIsNotShownALinkTheAgentOffered(t *testing.T) {
	f := sharing(t)
	const secret = "code=s3cret"
	args := `{"url":"https://ci.example.com/login?` + secret + `"}`
	// The fake agent's lines, built here, as a transcript is never written
	// out whole in a test's source.
	var text string
	for _, l := range []map[string]any{
		{"id": "l1", "call_id": "c1", "node_tool": "request_link", "role": "tool", "text": args},
		{"id": "l3", "call_id": "sub", "delegate": true, "node_tool": "request_link", "role": "tool", "text": "look", "input": args},
	} {
		b, err := json.Marshal(l)
		must(t, err)
		text += string(b) + "\n"
	}
	writeTranscript(t, f, text)
	f.PutLive(sessionID, &apppb.Item{Id: "l2", Kind: &apppb.Item_ToolCall{ToolCall: &apppb.ToolCall{
		CallId: "c2", Tool: "mcp__vandra__request_link", Input: args}}},
		// An ACP agent's call: a kind, the tool named in its title alone.
		&apppb.Item{Id: "l4", Kind: &apppb.Item_ToolCall{ToolCall: &apppb.ToolCall{
			CallId: "c4", Tool: "execute", Title: "MCP Tool request_link", Input: `{"ServerName":"vandra","ToolName":"request_link","Arguments":` + args + `}`}}},
		// A command that merely names the tool is shown as it is.
		&apppb.Item{Id: "l5", Kind: &apppb.Item_ToolCall{ToolCall: &apppb.ToolCall{
			CallId: "c5", Tool: "execute", Title: "rg request_link", Input: `{"command":"rg request_link"}`}}})
	_, guest := f.invite(t, whole(apppb.ShareLevel_SHARE_LEVEL_VIEW))
	for _, name := range []string{"/transcript", "/live"} {
		page, err := f.ReadGuestLog(f.ctx, guest, prefix(guest)+name, 0, 20, 1<<20)
		must(t, err)
		calls := 0
		for _, b := range page.Entries {
			if bytes.Contains(b, []byte(secret)) {
				t.Fatalf("%s showed the link", name)
			}
			it := &apppb.Item{}
			if name == "/live" {
				e := &apppb.LiveEntry{}
				must(t, proto.Unmarshal(b, e))
				it = e.GetWhole()
			} else {
				must(t, proto.Unmarshal(b, it))
			}
			if c := it.GetToolCall(); c != nil {
				calls++
				if c.GetCallId() == "c5" && c.GetInput() == "" {
					t.Fatalf("%s hid a command naming the tool", name)
				}
			}
		}
		if want := map[string]int{"/transcript": 2, "/live": 3}[name]; calls != want {
			t.Fatalf("%s showed %d calls", name, calls)
		}
	}
	data, ok, err := f.ReadGuestBlob(f.ctx, guest, prefix(guest)+"/subagent/"+sessionID+"/sub")
	must(t, err)
	items := &apppb.Items{}
	must(t, proto.Unmarshal(data, items))
	if !ok || len(items.GetItems()) != 1 || bytes.Contains(data, []byte(secret)) {
		t.Fatalf("the subagent's call: %v %v", ok, items)
	}
}

// A guest's message leaves a link the agent offered the Network's own
// people as it was.
func TestAGuestsMessageLeavesALinkOffered(t *testing.T) {
	f := sharing(t)
	id, err := f.OpenLink(f.ctx, sessionID)
	must(t, err)
	_, guest := f.invite(t, whole(apppb.ShareLevel_SHARE_LEVEL_MESSAGE))
	must(t, f.command(guest, "session.send", &apppb.SendMessage{Text: "hello"}))
	p := &apppb.Prompt{}
	must(t, f.Get(f.ctx, "prompts", id, p))
	if p.GetClosed() != nil {
		t.Fatalf("closed by a guest's message: %v", p.GetClosed())
	}
}
