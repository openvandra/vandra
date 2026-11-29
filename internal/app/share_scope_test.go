package app_test

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"image/png"
	"strings"
	"testing"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func TestGuestScopesFreezePickAndWidenTurns(t *testing.T) {
	f := sharing(t)
	text := `{"id":"u1","role":"user","text":"earlier"}
{"id":"a1","role":"agent","text":"one"}
{"id":"u2","role":"user","text":"later"}
{"id":"tool","role":"tool","text":"work","call_id":"call"}
{"id":"a2","role":"agent","text":"two"}
`
	writeTranscript(t, f, text)
	from := whole(apppb.ShareLevel_SHARE_LEVEL_VIEW)
	from.Scope = &apppb.CreateInvite_From{From: "u2"}
	_, p := f.invite(t, from)
	page, err := f.ReadGuestLog(f.ctx, p, prefix(p)+"/transcript", 0, 20, 1<<20)
	must(t, err)
	if len(page.Entries) != 3 {
		t.Fatalf("from: got %d items", len(page.Entries))
	}
	first := &apppb.Item{}
	must(t, proto.Unmarshal(page.Entries[0], first))
	if first.GetId() != "u2" {
		t.Fatal("earlier item leaked")
	}
	bad := proto.CloneOf(from)
	bad.Scope = &apppb.CreateInvite_From{From: "a1"}
	_, err = f.Query(f.ctx, member, "share.invite", bad)
	refused(t, "invalid", err)
	pick := whole(apppb.ShareLevel_SHARE_LEVEL_VIEW)
	pick.Scope = &apppb.CreateInvite_Pick{Pick: &apppb.ItemIds{Ids: []string{"a2", "u1"}}}
	_, picked := f.invite(t, pick)
	rangeQ := whole(apppb.ShareLevel_SHARE_LEVEL_VIEW)
	rangeQ.Scope = &apppb.CreateInvite_Range{Range: &apppb.ItemRange{First: "tool", Last: "tool"}}
	_, ranged := f.invite(t, rangeQ)
	for _, ids := range [][]string{nil, {"tool"}, {"missing"}, {"u1", "u1"}} {
		q := proto.CloneOf(pick)
		q.Scope = &apppb.CreateInvite_Pick{Pick: &apppb.ItemIds{Ids: ids}}
		_, err := f.Query(f.ctx, member, "share.invite", q)
		refused(t, "invalid", err)
	}
	writeTranscript(t, f, text+`{"id":"u3","role":"user","text":"new"}`+"\n")
	for _, tc := range []struct {
		peer keywire.Peer
		want []string
	}{{picked, []string{"u1", "a2"}}, {ranged, []string{"u2", "tool", "a2"}}} {
		page, err := f.ReadGuestLog(f.ctx, tc.peer, prefix(tc.peer)+"/transcript", 0, 20, 1<<20)
		must(t, err)
		if len(page.Entries) != len(tc.want) {
			t.Fatalf("frozen: %d", len(page.Entries))
		}
		for i, b := range page.Entries {
			it := &apppb.Item{}
			must(t, proto.Unmarshal(b, it))
			if it.GetId() != tc.want[i] {
				t.Fatalf("got %s want %s", it.GetId(), tc.want[i])
			}
		}
		_, err = f.ReadGuestEntities(f.ctx, tc.peer, prefix(tc.peer)+"/live", 0, 10, 1<<20)
		refused(t, "forbidden", err)
		_, _, err = f.ReadGuestBlob(f.ctx, tc.peer, prefix(tc.peer)+"/subagent/"+sessionID+"/call")
		refused(t, "forbidden", err)
	}
	page, err = f.ReadGuestLog(f.ctx, p, prefix(p)+"/transcript", 3, 20, 1<<20)
	must(t, err)
	if len(page.Entries) != 1 {
		t.Fatal("from did not follow growth")
	}
}

func TestShareSnapshotCopiesOnlyNamedImages(t *testing.T) {
	f := sharing(t)
	// A synthetic one-pixel PNG, never an account or a real transcript.
	picture, _ := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+jBnsAAAAASUVORK5CYII=")
	text := fmt.Sprintf("{\"id\":\"u1\",\"role\":\"user\",\"text\":\"picture\"}\n{\"id\":\"image\",\"role\":\"result\",\"images\":[\"%s\"]}\n{\"id\":\"delegate\",\"role\":\"tool\",\"delegate\":true,\"call_id\":\"sub\"}\n{\"id\":\"a1\",\"role\":\"agent\",\"text\":\"done\"}\n", base64.StdEncoding.EncodeToString(picture))
	writeTranscript(t, f, text)
	_, wholePeer := f.invite(t, whole(apppb.ShareLevel_SHARE_LEVEL_VIEW))
	q := whole(apppb.ShareLevel_SHARE_LEVEL_VIEW)
	q.Scope = &apppb.CreateInvite_Range{Range: &apppb.ItemRange{First: "u1", Last: "a1"}}
	_, frozen := f.invite(t, q)
	frozenLog, err := f.ReadGuestLog(f.ctx, frozen, prefix(frozen)+"/transcript", 0, 20, 1<<20)
	must(t, err)
	var frozenName, wholeName string
	for _, p := range []keywire.Peer{frozen, wholePeer} {
		page, err := f.ReadGuestLog(f.ctx, p, prefix(p)+"/transcript", 0, 20, 1<<20)
		must(t, err)
		it := &apppb.Item{}
		must(t, proto.Unmarshal(page.Entries[1], it))
		name := it.GetToolResult().GetImages()[0].GetBlob()
		data, ok, err := f.ReadGuestBlob(f.ctx, p, name)
		must(t, err)
		if !ok || !bytes.Equal(data, picture) {
			t.Fatal("named image unavailable")
		}
		if p.Key == frozen.Key && p.Guest.Share == frozen.Guest.Share {
			frozenName = name
		} else {
			wholeName = name
		}
	}
	// Rewriting native history must not change the frozen copy.
	writeTranscript(t, f, "{\"id\":\"new\",\"role\":\"user\",\"text\":\"rewritten\"}\n")
	data, ok, err := f.ReadGuestBlob(f.ctx, frozen, frozenName)
	must(t, err)
	if !ok || !bytes.Equal(data, picture) {
		t.Fatal("snapshot image was not copied")
	}
	_, _, err = f.ReadGuestBlob(f.ctx, wholePeer, wholeName)
	refused(t, "forbidden", err)
	_, _, err = f.ReadGuestBlob(f.ctx, frozen, prefix(frozen)+"/subagent/"+sessionID+"/sub")
	refused(t, "forbidden", err)
	again, err := f.ReadGuestLog(f.ctx, frozen, prefix(frozen)+"/transcript", 0, 20, 1<<20)
	must(t, err)
	if frozenLog.Epoch != again.Epoch {
		t.Fatal("snapshot epoch changed")
	}
}

func TestShareScopesUseRecordedTurnInsteadOfSplittingUserItems(t *testing.T) {
	f := sharing(t)
	writeTranscript(t, f, "{\"id\":\"u1\",\"role\":\"user\"}\n{\"id\":\"u2\",\"role\":\"user\"}\n{\"id\":\"a1\",\"role\":\"agent\"}\n{\"id\":\"u3\",\"role\":\"user\"}\n")
	_, p := f.invite(t, whole(apppb.ShareLevel_SHARE_LEVEL_VIEW))
	page, err := f.ReadGuestLog(f.ctx, p, prefix(p)+"/transcript", 0, 10, 1<<20)
	must(t, err)
	end := uint64(3)
	must(t, f.Put(f.ctx, "turns/"+sessionID, "0000000000000001", &apppb.Turn{Id: "0000000000000001", Epoch: page.Epoch[:], Start: 0, End: &end}))
	for _, scope := range []*apppb.CreateInvite{{Scope: &apppb.CreateInvite_From{From: "u2"}}, {Scope: &apppb.CreateInvite_Range{Range: &apppb.ItemRange{First: "u2", Last: "u2"}}}} {
		q := whole(apppb.ShareLevel_SHARE_LEVEL_VIEW)
		q.Scope = scope.GetScope()
		_, peer := f.invite(t, q)
		page, err := f.ReadGuestLog(f.ctx, peer, prefix(peer)+"/transcript", 0, 10, 1<<20)
		must(t, err)
		it := &apppb.Item{}
		must(t, proto.Unmarshal(page.Entries[0], it))
		if it.GetId() != "u1" {
			t.Fatal("turn was split")
		}
		if q.GetRange() != nil && len(page.Entries) != 3 {
			t.Fatal("range crossed turn boundary")
		}
	}
}

func TestGuestFromScopeRefusesOverflowAndForeignNames(t *testing.T) {
	f := sharing(t)
	writeTranscript(t, f, "{\"id\":\"u1\",\"role\":\"user\",\"text\":\"private\"}\n{\"id\":\"u2\",\"role\":\"user\",\"text\":\"shared\"}\n")
	q := whole(apppb.ShareLevel_SHARE_LEVEL_VIEW)
	q.Scope = &apppb.CreateInvite_From{From: "u2"}
	_, p := f.invite(t, q)
	page, err := f.ReadGuestLog(f.ctx, p, prefix(p)+"/transcript", ^uint64(0), 10, 1<<20)
	must(t, err)
	if len(page.Entries) != 0 {
		t.Fatal("offset overflow exposed earlier items")
	}
	_, other := f.invite(t, whole(apppb.ShareLevel_SHARE_LEVEL_VIEW))
	for _, name := range []string{prefix(other) + "/transcript", "transcript/" + sessionID, prefix(p) + "/transcript/extra"} {
		_, err := f.ReadGuestLog(f.ctx, p, name, 0, 10, 1<<20)
		refused(t, "forbidden", err)
	}
	_, _, err = f.ReadGuestBlob(f.ctx, p, prefix(other)+"/image/guessed")
	refused(t, "forbidden", err)
	_, err = f.GuestBlobSink(f.ctx, p, prefix(other)+"/upload")
	refused(t, "forbidden", err)
	_, err = f.ReadGuestEntities(f.ctx, p, strings.ToUpper(prefix(p)), 0, 10, 1<<20)
	refused(t, "forbidden", err)
}

// A guest asking for a picture fitted to a side gets the smaller copy a
// member would, from a live share and from a snapshot alike.
func TestShareGuestsGetFittedImages(t *testing.T) {
	f := sharing(t)
	var b bytes.Buffer
	must(t, png.Encode(&b, image.NewGray(image.Rect(0, 0, 1200, 600))))
	picture := b.Bytes()
	text := fmt.Sprintf("{\"id\":\"u1\",\"role\":\"user\",\"text\":\"picture\"}\n{\"id\":\"image\",\"role\":\"result\",\"images\":[\"%s\"]}\n{\"id\":\"a1\",\"role\":\"agent\",\"text\":\"done\"}\n", base64.StdEncoding.EncodeToString(picture))
	writeTranscript(t, f, text)
	_, live := f.invite(t, whole(apppb.ShareLevel_SHARE_LEVEL_VIEW))
	q := whole(apppb.ShareLevel_SHARE_LEVEL_VIEW)
	q.Scope = &apppb.CreateInvite_Range{Range: &apppb.ItemRange{First: "u1", Last: "a1"}}
	_, frozen := f.invite(t, q)
	for _, p := range []keywire.Peer{live, frozen} {
		page, err := f.ReadGuestLog(f.ctx, p, prefix(p)+"/transcript", 0, 20, 1<<20)
		must(t, err)
		it := &apppb.Item{}
		must(t, proto.Unmarshal(page.Entries[1], it))
		data, ok, err := f.ReadGuestBlobFit(f.ctx, p, it.GetToolResult().GetImages()[0].GetBlob(), 300)
		must(t, err)
		c, _, err := image.DecodeConfig(bytes.NewReader(data))
		if !ok || err != nil || c.Width >= 1200 {
			t.Fatalf("guest got %dx%d (%v, %v)", c.Width, c.Height, ok, err)
		}
	}
}
