package app_test

import (
	"bytes"
	"slices"
	"testing"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// A guest of a scope that goes on hears which calls still run in the
// background, but not what they are; a guest of a fixed range hears of
// none.
func TestGuestBackgroundCallsBoundary(t *testing.T) {
	f := sharing(t)
	writeTranscript(t, f, "{\"id\":\"u1\",\"role\":\"user\",\"text\":\"go\"}\n{\"id\":\"a1\",\"role\":\"agent\",\"text\":\"done\"}\n")
	var s apppb.Session
	must(t, f.Get(f.ctx, "sessions", sessionID, &s))
	s.Background = []*apppb.BackgroundTask{{Task: "t1", Call: "call-1", Title: "secret subagent", Kind: apppb.ToolKind_TOOL_KIND_DELEGATE}}
	must(t, f.Put(f.ctx, "sessions", sessionID, &s))

	view := func(p keywire.Peer) (*apppb.SharedSession, []byte) {
		t.Helper()
		page, err := f.ReadGuestEntities(f.ctx, p, prefix(p), 0, 10, 1<<20)
		must(t, err)
		v := &apppb.SharedSession{}
		must(t, proto.Unmarshal(page.Rows[0].Data, v))
		return v, page.Rows[0].Data
	}
	_, live := f.invite(t, whole(apppb.ShareLevel_SHARE_LEVEL_VIEW))
	v, raw := view(live)
	if !slices.Equal(v.GetBackgroundCalls(), []string{"call-1"}) {
		t.Fatalf("live guest heard %v", v.GetBackgroundCalls())
	}
	if bytes.Contains(raw, []byte("secret subagent")) {
		t.Fatal("a guest below MANAGE was told what the task is")
	}

	q := whole(apppb.ShareLevel_SHARE_LEVEL_VIEW)
	q.Scope = &apppb.CreateInvite_Range{Range: &apppb.ItemRange{First: "u1", Last: "a1"}}
	_, frozen := f.invite(t, q)
	if v, _ := view(frozen); len(v.GetBackgroundCalls()) != 0 {
		t.Fatalf("fixed range guest heard %v", v.GetBackgroundCalls())
	}
}
