package app_test

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func TestGuestUploadsAreBoundedAndCannotBeGuessed(t *testing.T) {
	f := sharing(t)
	_, p := f.invite(t, whole(apppb.ShareLevel_SHARE_LEVEL_MESSAGE))
	sink, err := f.GuestBlobSink(f.ctx, p, prefix(p)+"/upload")
	must(t, err)
	refused(t, "forbidden", func() error { _, err := sink.WriteBlob(f.ctx, p, "", make([]byte, (10<<20)+1)); return err }())
	name, err := sink.WriteBlob(f.ctx, p, "", []byte("synthetic attachment"))
	must(t, err)
	other := p
	other.Key = keywire.Key{8}
	refused(t, "forbidden", f.command(other, "session.send", &apppb.SendMessage{Text: "steal", Attachments: []*apppb.Attachment{{Blob: name, Name: "file.txt"}}}))
	must(t, f.command(p, "session.send", &apppb.SendMessage{Text: "attached", Attachments: []*apppb.Attachment{{Blob: name, Name: "file.txt"}}}))
	for _, blob := range []string{prefix(p) + "/image/guessed", prefix(p) + "/subagent/" + sessionID + "/guessed", name, "image/" + sessionID + "/guessed"} {
		_, _, err := f.ReadGuestBlob(f.ctx, p, blob)
		refused(t, "forbidden", err)
	}
}

func TestShareAuditKeepsNewestWithinCountAndAge(t *testing.T) {
	f := sharing(t)
	old := time.Now().Add(-91 * 24 * time.Hour).UnixMilli()
	now := time.Now().UnixMilli()
	events := []*apppb.AuditEvent{{Id: fmt.Sprintf("%012x%016x", old, 0), AtMs: old, Kind: apppb.AuditKind_AUDIT_KIND_INVITE_CREATED}}
	for i := range 10000 {
		events = append(events, &apppb.AuditEvent{Id: fmt.Sprintf("%012x%016x", now, i), AtMs: now, Kind: apppb.AuditKind_AUDIT_KIND_INVITE_CREATED})
	}
	must(t, f.SeedAudit(f.ctx, events))
	must(t, f.Audit(f.ctx, &apppb.AuditEvent{Kind: apppb.AuditKind_AUDIT_KIND_GUEST_SENT}))
	rows := liveRows(f.rows(t, "audit"))
	if len(rows) != 10000 {
		t.Fatalf("audit count %d", len(rows))
	}
	for _, e := range rows {
		a := &apppb.AuditEvent{}
		must(t, proto.Unmarshal(e.Data, a))
		if a.GetAtMs() < now {
			t.Fatal("old audit retained")
		}
		if e.ID == events[1].GetId() {
			t.Fatal("oldest event survived full audit")
		}
	}
}

func TestShareCountsAndUploadCountAreBounded(t *testing.T) {
	f := sharing(t)
	for range 64 {
		_, err := f.Query(f.ctx, member, "share.invite", whole(apppb.ShareLevel_SHARE_LEVEL_VIEW))
		must(t, err)
	}
	_, err := f.Query(f.ctx, member, "share.invite", whole(apppb.ShareLevel_SHARE_LEVEL_VIEW))
	refused(t, "busy", err)
	// Active shares do not count toward the per-session pending bound.
	c := f.tokens.invites[0]
	p := keywire.Peer{Role: keywire.RoleGuest, Key: keywire.Key{7}, Guest: &keywire.GuestPeer{Share: c.id, Network: keywire.NetworkID{9}}}
	_, err = f.App.Accept(f.ctx, keywire.AcceptRequest{Share: c.id, InviteKey: c.key, Grant: c.grant, Grantee: p.Grantee()})
	must(t, err)
	_, err = f.Query(f.ctx, member, "share.invite", whole(apppb.ShareLevel_SHARE_LEVEL_VIEW))
	must(t, err)
	uploads := sharing(t)
	_, guest := uploads.invite(t, whole(apppb.ShareLevel_SHARE_LEVEL_MESSAGE))
	sink, err := uploads.GuestBlobSink(uploads.ctx, guest, prefix(guest)+"/upload")
	must(t, err)
	for i := range 128 {
		_, err := sink.WriteBlob(uploads.ctx, guest, "", []byte(fmt.Sprintf("synthetic %d", i)))
		must(t, err)
	}
	_, err = sink.WriteBlob(uploads.ctx, guest, "", []byte("overflow"))
	refused(t, "busy", err)
	_, err = sink.WriteBlob(uploads.ctx, guest, "", []byte("synthetic 0"))
	must(t, err)
}

func TestShareConnectionsAndDevicesAreAudited(t *testing.T) {
	f := sharing(t)
	c, p := f.invite(t, whole(apppb.ShareLevel_SHARE_LEVEL_MESSAGE))
	must(t, f.App.GuestConnected(f.ctx, p, "direct"))
	must(t, f.App.GuestDisconnected(f.ctx, p, "direct"))
	request := &apppb.Request{Id: "permission", SessionId: sessionID, Guest: &apppb.Guest{Share: c.id[:], Network: p.Guest.Network[:], Device: p.Key[:]}, Kind: &apppb.Request_Permission{Permission: &apppb.Permission{Options: []*apppb.Option{{Id: "allow"}}}}}
	must(t, f.Put(f.ctx, "requests", request.GetId(), request))
	must(t, f.DeviceAnswer(f.ctx, member, &apppb.AnswerRequest{RequestId: request.GetId(), OptionId: "allow"}))
	found := map[apppb.AuditKind]bool{}
	for _, e := range liveRows(f.rows(t, "audit")) {
		a := &apppb.AuditEvent{}
		must(t, proto.Unmarshal(e.Data, a))
		if a.GetKind() == apppb.AuditKind_AUDIT_KIND_GUEST_CONNECTED || a.GetKind() == apppb.AuditKind_AUDIT_KIND_GUEST_DISCONNECTED {
			if a.GetPath() != "direct" || a.GetGuest() == nil {
				t.Fatal("connection attribution lost")
			}
		}
		if a.GetKind() == apppb.AuditKind_AUDIT_KIND_GUEST_ANSWERED && !bytes.Equal(a.GetBy(), member.Key[:]) {
			t.Fatal("device answer not attributed")
		}
		found[a.GetKind()] = true
	}
	for _, kind := range []apppb.AuditKind{apppb.AuditKind_AUDIT_KIND_GUEST_CONNECTED, apppb.AuditKind_AUDIT_KIND_GUEST_DISCONNECTED, apppb.AuditKind_AUDIT_KIND_GUEST_ANSWERED} {
		if !found[kind] {
			t.Fatalf("missing audit %s", kind)
		}
	}
}

func TestShareNodeAndReviewCapacityRefuseOverflow(t *testing.T) {
	full := sharing(t)
	for i := range 1000 {
		id := fmt.Sprintf("%032x", i)
		must(t, full.PutIndexed(full.ctx, "shares", id, &apppb.Share{Id: bytes.Repeat([]byte{1}, 16)}))
	}
	_, err := full.Query(full.ctx, member, "share.invite", whole(apppb.ShareLevel_SHARE_LEVEL_VIEW))
	refused(t, "busy", err)
	f := sharing(t)
	q := whole(apppb.ShareLevel_SHARE_LEVEL_MESSAGE)
	q.Review = true
	_, p := f.invite(t, q)
	must(t, f.command(p, "session.send", &apppb.SendMessage{Text: strings.Repeat("x", 64<<10)}))
	refused(t, "busy", f.command(p, "session.send", &apppb.SendMessage{Text: strings.Repeat("x", 64<<10)}))
	must(t, f.command(p, "session.send", &apppb.SendMessage{Text: "within the byte bound"}))
	if len(liveRows(f.rows(t, "reviews"))) != 2 {
		t.Fatal("review overflow was kept")
	}
}

func TestGuestSubscriptionAuditUsesCanonicalShare(t *testing.T) {
	f := sharing(t)
	_, p := f.invite(t, whole(apppb.ShareLevel_SHARE_LEVEL_VIEW))
	f.Viewed(f.ctx, p, prefix(p)+"/transcript")
	f.Viewed(f.ctx, p, "share/00000000000000000000000000000000/transcript")
	count := 0
	for _, e := range liveRows(f.rows(t, "audit")) {
		event := &apppb.AuditEvent{}
		must(t, proto.Unmarshal(e.Data, event))
		if event.GetKind() == apppb.AuditKind_AUDIT_KIND_GUEST_VIEWED {
			count++
			if event.GetSession() != sessionID || !bytes.Equal(event.GetGuest().GetDevice(), p.Key[:]) {
				t.Fatal("view audit lacks canonical identity")
			}
		}
	}
	if count != 1 {
		t.Fatalf("view audit count: %d", count)
	}
}

func TestShareTransportRefusalsAreAuditedBeforeProtocol(t *testing.T) {
	f := sharing(t)
	c, p := f.invite(t, whole(apppb.ShareLevel_SHARE_LEVEL_VIEW))
	must(t, f.App.RefuseInvite(f.ctx, keywire.AcceptRequest{Share: c.id, Grantee: p.Grantee(), Device: p.Key}, "forged"))
	must(t, f.App.RefuseGuest(f.ctx, p, "wss://relay.example.test", "signature"))
	var invite, guest bool
	for _, e := range liveRows(f.rows(t, "audit")) {
		a := &apppb.AuditEvent{}
		must(t, proto.Unmarshal(e.Data, a))
		if a.GetKind() == apppb.AuditKind_AUDIT_KIND_INVITE_REFUSED {
			invite = a.GetReason() == "forged" && a.GetSession() == sessionID
		}
		if a.GetKind() == apppb.AuditKind_AUDIT_KIND_GUEST_REFUSED {
			guest = a.GetReason() == "signature" && a.GetPath() == "wss://relay.example.test" && bytes.Equal(a.GetGuest().GetDevice(), p.Key[:])
		}
	}
	if !invite || !guest {
		t.Fatal("transport refusal audit missing")
	}
}
