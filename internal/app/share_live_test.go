package app_test

import (
	"testing"

	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// A guest follows its session's live log through its share, with the
// items' blobs named under the share, and reads those blobs.
func TestShareGuestFollowsTheLiveLog(t *testing.T) {
	f := sharing(t)
	_, guest := f.invite(t, whole(apppb.ShareLevel_SHARE_LEVEL_VIEW))
	blob := "image/" + sessionID + "/live/0/r1"
	f.PutLive(sessionID, &apppb.Item{Id: "r1", Kind: &apppb.Item_ToolResult{ToolResult: &apppb.ToolResult{CallId: "c1", Images: []*apppb.Image{{Blob: blob}}}}})
	page, err := f.ReadGuestLog(f.ctx, guest, prefix(guest)+"/live", 0, 10, 1<<20)
	must(t, err)
	if len(page.Entries) != 1 {
		t.Fatalf("got %d entries", len(page.Entries))
	}
	e := &apppb.LiveEntry{}
	must(t, proto.Unmarshal(page.Entries[0], e))
	if got := e.GetWhole().GetToolResult().GetImages()[0].GetBlob(); got != prefix(guest)+"/"+blob {
		t.Fatalf("blob named %q", got)
	}
	_, _, err = f.ReadGuestBlob(f.ctx, guest, prefix(guest)+"/image/"+sessionID+"/live/0/other")
	refused(t, "forbidden", err)
}
