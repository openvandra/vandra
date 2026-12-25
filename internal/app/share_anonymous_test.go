package app_test

import (
	"bytes"
	"context"
	"encoding/hex"
	"testing"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func (f shareFixture) anonymousInvite(t *testing.T, q *apppb.CreateInvite) (tokenCall, keywire.Peer) {
	t.Helper()
	_, err := f.Query(f.ctx, member, "share.invite", q)
	must(t, err)
	c := f.tokens.invites[len(f.tokens.invites)-1]
	p := keywire.Peer{Role: keywire.RoleGuest, Key: keywire.Key{7}, Guest: &keywire.GuestPeer{Share: c.id, Anonymous: true, Grant: c.grant}}
	_, err = f.App.Accept(f.ctx, keywire.AcceptRequest{Share: c.id, InviteKey: c.key, Grant: c.grant, Grantee: p.Grantee(), Data: []byte("Visitor"), Device: p.Key})
	must(t, err)
	return c, p
}

func checkAnonymous(t *testing.T, g *apppb.Guest, p keywire.Peer) {
	t.Helper()
	if g == nil || !g.GetAnonymous() || len(g.GetNetwork()) != 0 || !bytes.Equal(g.GetDevice(), p.Key[:]) || g.GetName() != "Visitor" {
		t.Fatalf("anonymous attribution: %+v", g)
	}
}

func TestAnonymousShareAuthority(t *testing.T) {
	f := sharing(t)
	c, p := f.anonymousInvite(t, whole(apppb.ShareLevel_SHARE_LEVEL_VIEW))
	q := keywire.AcceptRequest{Share: c.id, InviteKey: c.key, Grant: c.grant, Grantee: p.Grantee(), Data: []byte("Visitor"), Device: p.Key}
	first, err := f.App.Accept(f.ctx, q)
	must(t, err)
	again, err := f.App.Accept(f.ctx, q)
	must(t, err)
	if !bytes.Equal(first, again) {
		t.Fatal("retry changed share")
	}
	var s apppb.Share
	must(t, f.Get(f.ctx, "shares", hex.EncodeToString(c.id[:]), &s))
	if !s.GetAnonymous() || !bytes.Equal(s.GetGrantee(), p.Key[:]) || s.GetGranteeName() != "Visitor" {
		t.Fatalf("share identity: %+v", &s)
	}
	for _, g := range []keywire.Grantee{{ID: [32]byte{8}, Anonymous: true}, {ID: [32]byte(p.Key)}} {
		q.Grantee = g
		_, err := f.App.Accept(f.ctx, q)
		refused(t, "refused", err)
		if _, _, ok := f.App.Admit(c.id, g); ok {
			t.Fatal("wrong identity admitted")
		}
	}
	if _, _, ok := f.App.Admit(c.id, p.Grantee()); !ok {
		t.Fatal("matching key refused")
	}
	must(t, f.App.GuestConnected(f.ctx, p, "direct"))
	must(t, f.Get(f.ctx, "shares", hex.EncodeToString(c.id[:]), &s))
	if s.GetGuests() != 1 {
		t.Fatal("anonymous connection not counted")
	}
	_, err = f.Query(f.ctx, member, "share.revoke", &apppb.RevokeShare{Id: c.id[:]})
	must(t, err)
	if _, _, ok := f.App.Admit(c.id, p.Grantee()); ok {
		t.Fatal("revoked key admitted")
	}
	refused(t, "forbidden", f.command(p, "session.send", &apppb.SendMessage{Text: "revoked"}))
	must(t, f.App.GuestDisconnected(f.ctx, p, "direct"))
	if len(f.tokens.closed) != 1 || f.tokens.closed[0] != c.id {
		t.Fatal("anonymous share not closed")
	}
	for _, row := range liveRows(f.rows(t, "audit")) {
		var e apppb.AuditEvent
		must(t, proto.Unmarshal(row.Data, &e))
		if g := e.GetGuest(); g != nil {
			if (e.GetKind() == apppb.AuditKind_AUDIT_KIND_INVITE_REFUSED || e.GetKind() == apppb.AuditKind_AUDIT_KIND_GUEST_REFUSED) && bytes.Equal(g.GetNetwork(), p.Key[:]) {
				continue
			}
			if !g.GetAnonymous() || len(g.GetNetwork()) != 0 {
				t.Fatalf("audit identity: %+v", g)
			}
		}
	}
}

func TestAnonymousLevelsReviewAndPermission(t *testing.T) {
	f := sharing(t)
	_, view := f.anonymousInvite(t, whole(apppb.ShareLevel_SHARE_LEVEL_VIEW))
	refused(t, "forbidden", f.command(view, "session.send", &apppb.SendMessage{Text: "view"}))
	refused(t, "forbidden", f.command(view, "session.update", &apppb.UpdateSession{Permission: proto.String("full")}))
	q := whole(apppb.ShareLevel_SHARE_LEVEL_MESSAGE)
	q.Review = true
	_, message := f.anonymousInvite(t, q)
	must(t, f.command(message, "session.send", &apppb.SendMessage{Text: "held"}))
	refused(t, "forbidden", f.command(message, "session.update", &apppb.UpdateSession{Permission: proto.String("full")}))
	var s apppb.Session
	must(t, f.Get(f.ctx, "sessions", sessionID, &s))
	if f.starting(t).GetText() != "" || len(f.queue(t)) != 0 {
		t.Fatal("reviewed message reached agent")
	}
	rows := liveRows(f.rows(t, "reviews"))
	if len(rows) != 1 {
		t.Fatal("missing held message")
	}
	var review apppb.Review
	must(t, proto.Unmarshal(rows[0].Data, &review))
	checkAnonymous(t, review.GetGuest(), message)
	for _, level := range []apppb.ShareLevel{apppb.ShareLevel_SHARE_LEVEL_APPROVE, apppb.ShareLevel_SHARE_LEVEL_MANAGE} {
		q := whole(level)
		q.ExpiresMs = time.Now().Add(time.Hour).UnixMilli()
		_, p := f.anonymousInvite(t, q)
		if level == apppb.ShareLevel_SHARE_LEVEL_APPROVE {
			refused(t, "forbidden", f.command(p, "session.update", &apppb.UpdateSession{Permission: proto.String("full")}))
		} else {
			models, err := f.agent.Models(f.ctx)
			must(t, err)
			f.ConfigureAgent(f.agent, models)
			for _, permission := range []string{"ask", "full"} {
				must(t, f.Get(f.ctx, "sessions", sessionID, &s))
				must(t, f.command(p, "session.update", &apppb.UpdateSession{Permission: proto.String(permission), PermissionRevision: proto.Int64(s.GetPermissionRevision())}))
			}
			must(t, f.Get(f.ctx, "sessions", sessionID, &s))
			if s.GetPermission() != "full" {
				t.Fatal("MANAGE permission change was capped")
			}
			// Approving for the session is only the Network's own.
			refused(t, "forbidden", f.command(p, "session.update", &apppb.UpdateSession{Permission: proto.String("dangerous"), PermissionRevision: proto.Int64(s.GetPermissionRevision())}))
		}
		q.ExpiresMs = time.Now().Add(8 * 24 * time.Hour).UnixMilli()
		_, err := f.Query(f.ctx, member, "share.invite", q)
		refused(t, "invalid", err)
	}
}

func TestAnonymousQueuedTurnAndRequestAttribution(t *testing.T) {
	f := sharing(t)
	_, p := f.anonymousInvite(t, whole(apppb.ShareLevel_SHARE_LEVEL_MESSAGE))
	must(t, f.command(p, "session.send", &apppb.SendMessage{Text: "ask synthetic"}))
	must(t, f.command(p, "session.send", &apppb.SendMessage{Text: "queued"}))
	var s apppb.Session
	must(t, f.Get(f.ctx, "sessions", sessionID, &s))
	if len(f.queue(t)) != 1 {
		t.Fatal("missing queue")
	}
	checkAnonymous(t, f.queue(t)[0].GetGuest(), p)
	ctx, cancel := context.WithCancel(f.ctx)
	defer cancel()
	must(t, f.Step(ctx, sessionID))
	var request *apppb.Request
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		rows := liveRows(f.rows(t, "requests"))
		if len(rows) > 0 {
			request = &apppb.Request{}
			must(t, proto.Unmarshal(rows[0].Data, request))
			break
		}
		time.Sleep(time.Millisecond)
	}
	if request == nil {
		t.Fatal("agent never asked")
	}
	checkAnonymous(t, request.GetGuest(), p)
	refused(t, "forbidden", f.command(p, "request.answer", &apppb.AnswerRequest{RequestId: request.GetId(), OptionId: "allow"}))
	must(t, f.Command(f.ctx, member, "request.answer", &apppb.AnswerRequest{RequestId: request.GetId(), OptionId: "deny"}))
	f.Wait()
	var turn apppb.Turn
	must(t, f.Get(f.ctx, "turns/"+sessionID, "0000000000000001", &turn))
	checkAnonymous(t, turn.GetGuest(), p)
}

// A Network's guest goes by the name keywire proved for its Network, not
// one it claims; an anonymous guest's name must be one a person may be
// shown.
func TestShareGuestNames(t *testing.T) {
	f := sharing(t)
	_, err := f.Query(f.ctx, member, "share.invite", whole(apppb.ShareLevel_SHARE_LEVEL_VIEW))
	must(t, err)
	c := f.tokens.invites[len(f.tokens.invites)-1]
	network := keywire.Grantee{ID: [32]byte{9}}
	_, err = f.App.Accept(f.ctx, keywire.AcceptRequest{Share: c.id, InviteKey: c.key, Grant: c.grant, Grantee: network, Data: []byte("Claimed"), NetworkName: "Proven", Device: keywire.Key{7}})
	must(t, err)
	var s apppb.Share
	must(t, f.Get(f.ctx, "shares", hex.EncodeToString(c.id[:]), &s))
	if s.GetGranteeName() != "Proven" {
		t.Fatalf("named %q", s.GetGranteeName())
	}
	for _, name := range []string{"", " Padded", "Bidi\u202eoverride", "Line\nbreak"} {
		_, err := f.Query(f.ctx, member, "share.invite", whole(apppb.ShareLevel_SHARE_LEVEL_VIEW))
		must(t, err)
		c := f.tokens.invites[len(f.tokens.invites)-1]
		anon := keywire.Grantee{ID: [32]byte{7}, Anonymous: true}
		if _, err := f.App.Accept(f.ctx, keywire.AcceptRequest{Share: c.id, InviteKey: c.key, Grant: c.grant, Grantee: anon, Data: []byte(name), Device: keywire.Key{7}}); err == nil {
			t.Fatalf("anonymous guest named %q let in", name)
		}
	}
}
