package app_test

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// A link an agent offered may carry a sign-in: a guest reading the
// transcript or following the live log is shown the call, not its link.
func TestAGuestIsNotShownALinkTheAgentOffered(t *testing.T) {
	f := sharing(t)
	const secret = "code=s3cret"
	// The fake agent's line, built here, as a transcript is never written
	// out whole in a test's source.
	line, err := json.Marshal(map[string]string{"id": "l1", "call_id": "c1", "node_tool": "request_link",
		"role": "tool", "text": `{"url":"https://ci.example.com/login?` + secret + `"}`})
	must(t, err)
	writeTranscript(t, f, string(line)+"\n")
	f.PutLive(sessionID, &apppb.Item{Id: "l2", Kind: &apppb.Item_ToolCall{ToolCall: &apppb.ToolCall{
		CallId: "c2", Tool: "mcp__vandra__request_link", Input: `{"url":"https://ci.example.com/login?` + secret + `"}`}}})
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
			if it.GetToolCall() != nil {
				calls++
			}
		}
		if calls != 1 {
			t.Fatalf("%s showed %d calls", name, calls)
		}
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
