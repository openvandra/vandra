package app_test

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func TestGuestNamespaceLevelsAndQueueOwnership(t *testing.T) {
	f := sharing(t)
	_, view := f.invite(t, whole(apppb.ShareLevel_SHARE_LEVEL_VIEW))
	_, message := f.invite(t, whole(apppb.ShareLevel_SHARE_LEVEL_MESSAGE))
	p, err := f.ReadGuestEntities(f.ctx, view, prefix(view), 0, 10, 1<<20)
	must(t, err)
	if len(p.Rows) != 1 {
		t.Fatal("missing session")
	}
	_, err = f.ReadGuestLog(f.ctx, view, prefix(message)+"/live", 0, 10, 1<<20)
	refused(t, "forbidden", err)
	for _, name := range []string{prefix(message), prefix(message) + "/requests", "sessions", "requests", "connections", "turns/" + sessionID, "queue/" + sessionID, "translations/" + sessionID, prefix(view) + "/private"} {
		_, err := f.ReadGuestEntities(f.ctx, view, name, 0, 10, 1<<20)
		refused(t, "forbidden", err)
	}
	for _, command := range []struct {
		name string
		m    proto.Message
	}{
		{"session.send", &apppb.SendMessage{Text: "hello"}}, {"turn.cancel", &apppb.CancelTurn{}}, {"queue.remove", &apppb.Unqueue{Id: 1}}, {"queue.edit", &apppb.EditQueued{Id: 1, Text: "x"}}, {"request.answer", &apppb.AnswerRequest{}},
	} {
		refused(t, "forbidden", f.command(view, command.name, command.m))
	}
	_, err = f.GuestBlobSink(f.ctx, view, prefix(view)+"/upload")
	refused(t, "forbidden", err)
	must(t, f.command(message, "session.send", &apppb.SendMessage{Text: "first"}))
	must(t, f.command(message, "session.send", &apppb.SendMessage{Text: "second"}))
	var s apppb.Session
	must(t, f.Get(f.ctx, "sessions", sessionID, &s))
	if len(f.queue(t)) != 1 || f.queue(t)[0].GetGuest() == nil {
		t.Fatal("guest provenance missing")
	}
	queued := f.queue(t)[0].GetId()
	other := message
	other.Key = keywire.Key{8}
	refused(t, "forbidden", f.command(other, "queue.edit", &apppb.EditQueued{Id: queued, Text: "stolen"}))
	refused(t, "forbidden", f.command(other, "queue.remove", &apppb.Unqueue{Id: queued}))
	refused(t, "forbidden", f.command(other, "turn.cancel", &apppb.CancelTurn{}))
	refused(t, "forbidden", f.command(other, "session.send", &apppb.SendMessage{Text: "steer", Steer: true}))
	must(t, f.command(message, "queue.edit", &apppb.EditQueued{Id: queued, Text: "edited"}))
	must(t, f.command(message, "queue.remove", &apppb.Unqueue{Id: queued}))
	must(t, f.command(message, "turn.cancel", &apppb.CancelTurn{}))
}

func TestGuestReviewHoldsAllowsAndPermanentlyDrops(t *testing.T) {
	f := sharing(t)
	q := whole(apppb.ShareLevel_SHARE_LEVEL_MESSAGE)
	q.Review = true
	_, p := f.invite(t, q)
	must(t, f.command(p, "session.send", &apppb.SendMessage{Text: "held"}))
	var s apppb.Session
	must(t, f.Get(f.ctx, "sessions", sessionID, &s))
	if f.starting(t).GetText() != "" || len(f.queue(t)) != 0 {
		t.Fatal("review reached agent")
	}
	rows := liveRows(f.rows(t, "reviews"))
	if len(rows) != 1 {
		t.Fatal("missing review")
	}
	page, err := f.ReadGuestEntities(f.ctx, p, prefix(p), 0, 10, 1<<20)
	must(t, err)
	view := &apppb.SharedSession{}
	must(t, proto.Unmarshal(page.Rows[0].Data, view))
	if len(view.GetWaiting()) != 1 || view.GetWaiting()[0] != "held" {
		t.Fatal("own waiting message absent")
	}
	other := p
	other.Key = keywire.Key{8}
	page, err = f.ReadGuestEntities(f.ctx, other, prefix(other), 0, 10, 1<<20)
	must(t, err)
	must(t, proto.Unmarshal(page.Rows[0].Data, view))
	if len(view.GetWaiting()) != 0 {
		t.Fatal("another guest saw waiting text")
	}
	must(t, f.Command(f.ctx, member, "request.answer", &apppb.AnswerRequest{RequestId: rows[0].ID, Allow: false}))
	refused(t, "not_found", f.Command(f.ctx, member, "request.answer", &apppb.AnswerRequest{RequestId: rows[0].ID, Allow: true}))
	must(t, f.Get(f.ctx, "sessions", sessionID, &s))
	if f.starting(t).GetText() != "" {
		t.Fatal("refused review reached agent")
	}
	must(t, f.command(p, "session.send", &apppb.SendMessage{Text: "allowed"}))
	rows = liveRows(f.rows(t, "reviews"))
	must(t, f.Command(f.ctx, member, "request.answer", &apppb.AnswerRequest{RequestId: rows[0].ID, Allow: true}))
	must(t, f.Get(f.ctx, "sessions", sessionID, &s))
	if f.starting(t).GetText() != "allowed" {
		t.Fatal("allowed review was not delivered")
	}
	var allowed, denied bool
	for _, e := range liveRows(f.rows(t, "audit")) {
		a := &apppb.AuditEvent{}
		must(t, proto.Unmarshal(e.Data, a))
		switch a.GetKind() {
		case apppb.AuditKind_AUDIT_KIND_REVIEW_ALLOWED:
			allowed = bytes.Equal(a.GetBy(), member.Key[:])
		case apppb.AuditKind_AUDIT_KIND_REVIEW_REFUSED:
			denied = bytes.Equal(a.GetBy(), member.Key[:])
		}
	}
	if !allowed || !denied {
		t.Fatal("review audit or device attribution missing")
	}
}

func TestGuestRequestAnswerBoundary(t *testing.T) {
	f := sharing(t)
	_, p := f.invite(t, whole(apppb.ShareLevel_SHARE_LEVEL_MESSAGE))
	q := whole(apppb.ShareLevel_SHARE_LEVEL_APPROVE)
	q.ExpiresMs = time.Now().Add(time.Hour).UnixMilli()
	_, approve := f.invite(t, q)
	guest := &apppb.Guest{Share: p.Guest.Share[:], Network: p.Guest.Network[:], Device: p.Key[:]}
	permission := &apppb.Request{Id: "permission", SessionId: sessionID, Guest: guest, Kind: &apppb.Request_Permission{Permission: &apppb.Permission{Options: []*apppb.Option{{Id: "allow"}}}}}
	question := &apppb.Request{Id: "question", SessionId: sessionID, Guest: guest, Kind: &apppb.Request_Questions{Questions: &apppb.Questions{}}}
	must(t, f.Put(f.ctx, "requests", permission.GetId(), permission))
	must(t, f.Put(f.ctx, "requests", question.GetId(), question))
	rows, err := f.ReadGuestEntities(f.ctx, p, prefix(p)+"/requests", 0, 10, 1<<20)
	must(t, err)
	if len(rows.Rows) != 1 || rows.Rows[0].ID != "question" {
		t.Fatal("MESSAGE request filter leaked permission")
	}
	refused(t, "forbidden", f.command(p, "request.answer", &apppb.AnswerRequest{RequestId: "permission", OptionId: "allow"}))
	other := p
	other.Key = keywire.Key{8}
	refused(t, "forbidden", f.command(other, "request.answer", &apppb.AnswerRequest{RequestId: "question"}))
	rows, err = f.ReadGuestEntities(f.ctx, approve, prefix(approve)+"/requests", 0, 10, 1<<20)
	must(t, err)
	if len(rows.Rows) != 2 {
		t.Fatal("APPROVE cannot see all requests")
	}
	must(t, f.command(p, "request.answer", &apppb.AnswerRequest{RequestId: "question"}))
	must(t, f.command(approve, "request.answer", &apppb.AnswerRequest{RequestId: "permission", OptionId: "allow"}))
	permission.Id = "other-session"
	permission.SessionId = "sessionbbbbbbbbbbbbbbbbbbb"
	must(t, f.Put(f.ctx, "requests", permission.GetId(), permission))
	refused(t, "forbidden", f.command(approve, "request.answer", &apppb.AnswerRequest{RequestId: permission.GetId(), OptionId: "allow"}))
}

func TestGuestTurnUsesAskingLevelAndKeepsProvenance(t *testing.T) {
	f := sharing(t)
	_, p := f.invite(t, whole(apppb.ShareLevel_SHARE_LEVEL_MESSAGE))
	ctx, cancel := context.WithCancel(f.ctx)
	defer cancel()
	must(t, f.command(p, "session.send", &apppb.SendMessage{Text: "ask synthetic"}))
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
		t.Fatal("fake agent never asked")
	}
	if !bytes.Equal(request.GetGuest().GetShare(), p.Guest.Share[:]) {
		t.Fatal("request lost guest")
	}
	var s apppb.Session
	must(t, f.Get(f.ctx, "sessions", sessionID, &s))
	if s.GetPermission() != "full" || s.GetApplied().GetLevel() != "ask" {
		t.Fatalf("stored=%s applied=%s", s.GetPermission(), s.GetApplied().GetLevel())
	}
	refused(t, "forbidden", f.command(p, "request.answer", &apppb.AnswerRequest{RequestId: request.GetId(), OptionId: "allow"}))
	// This Network can answer the guest turn's permission request.
	must(t, f.Command(f.ctx, member, "request.answer", &apppb.AnswerRequest{RequestId: request.GetId(), OptionId: "deny"}))
	f.Wait()
	var turn apppb.Turn
	must(t, f.Get(f.ctx, "turns/"+sessionID, "0000000000000001", &turn))
	if turn.GetGuest() == nil || turn.GetOutcome() == nil {
		t.Fatal("turn lost guest or completion")
	}
}

func TestGuestQueuesRetainProvenanceWhenPromoted(t *testing.T) {
	f := sharing(t)
	_, p := f.invite(t, whole(apppb.ShareLevel_SHARE_LEVEL_MESSAGE))
	must(t, f.command(p, "session.send", &apppb.SendMessage{Text: "first"}))
	must(t, f.command(p, "session.send", &apppb.SendMessage{Text: "ask second"}))
	ctx, cancel := context.WithCancel(f.ctx)
	defer cancel()
	must(t, f.Step(ctx, sessionID))
	f.Wait()
	must(t, f.Step(ctx, sessionID))
	var request *apppb.Request
	for until := time.Now().Add(5 * time.Second); time.Now().Before(until); {
		rows := liveRows(f.rows(t, "requests"))
		if len(rows) > 0 {
			request = &apppb.Request{}
			must(t, proto.Unmarshal(rows[0].Data, request))
			break
		}
		time.Sleep(time.Millisecond)
	}
	if request == nil || !bytes.Equal(request.GetGuest().GetDevice(), p.Key[:]) {
		t.Fatal("promoted queue lost guest")
	}
	must(t, f.DeviceAnswer(f.ctx, member, &apppb.AnswerRequest{RequestId: request.GetId(), OptionId: "deny"}))
	f.Wait()
	var turn apppb.Turn
	must(t, f.Get(f.ctx, "turns/"+sessionID, "0000000000000002", &turn))
	if turn.GetGuest() == nil {
		t.Fatal("promoted turn lost guest")
	}
}

func TestGuestTurnCannotRunWithoutAskingLevel(t *testing.T) {
	f := sharing(t)
	_, p := f.invite(t, whole(apppb.ShareLevel_SHARE_LEVEL_MESSAGE))
	f.NoAskingPermission()
	refused(t, "unavailable", f.command(p, "session.send", &apppb.SendMessage{Text: "unsafe"}))
	var s apppb.Session
	must(t, f.Get(f.ctx, "sessions", sessionID, &s))
	if f.starting(t).GetText() != "" || s.GetPermission() != "full" {
		t.Fatal("unsafe turn changed session")
	}
}

func TestGuestCannotReachOtherSessionsThroughNodeTools(t *testing.T) {
	f := sharing(t)
	_, p := f.invite(t, whole(apppb.ShareLevel_SHARE_LEVEL_MESSAGE))
	must(t, f.Put(f.ctx, "sessions", "bbbbbbbbbbbbbbbbbbbbbbbbba", &apppb.Session{Id: "bbbbbbbbbbbbbbbbbbbbbbbbba", Title: "Private title", Agent: "fake", Cwd: "/synthetic/private", State: apppb.SessionState_SESSION_STATE_IDLE}))
	for _, call := range []string{"call session_list {}", `call session_read {"session":"vandra://networks/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa/nodes/aaaaaaaaaaaaaaaaaaaaaaaaaa/sessions/bbbbbbbbbbbbbbbbbbbbbbbbba"}`} {
		must(t, f.command(p, "session.send", &apppb.SendMessage{Text: call}))
		must(t, f.Step(f.ctx, sessionID))
		f.Wait()
	}
	page, err := f.ReadGuestLog(f.ctx, p, prefix(p)+"/transcript", 0, 100, 1<<20)
	must(t, err)
	refusedTool := 0
	for _, b := range page.Entries {
		it := &apppb.Item{}
		must(t, proto.Unmarshal(b, it))
		if strings.Contains(it.GetToolResult().GetOutput(), "Private title") {
			t.Fatal("Node tool exposed another session")
		}
		if strings.Contains(it.GetToolResult().GetOutput(), "forbidden") {
			refusedTool++
		}
	}
	if refusedTool != 2 {
		t.Fatal("Node tool was not refused")
	}
}

func TestApproveCanStopAnOwnNetworkTurnWhileMessageCannot(t *testing.T) {
	f := sharing(t)
	_, message := f.invite(t, whole(apppb.ShareLevel_SHARE_LEVEL_MESSAGE))
	q := whole(apppb.ShareLevel_SHARE_LEVEL_APPROVE)
	q.ExpiresMs = time.Now().Add(time.Hour).UnixMilli()
	_, approve := f.invite(t, q)
	must(t, f.Command(f.ctx, member, "session.send", &apppb.SendMessage{SessionId: sessionID, Text: "own Network"}))
	refused(t, "forbidden", f.command(message, "turn.cancel", &apppb.CancelTurn{}))
	must(t, f.command(approve, "turn.cancel", &apppb.CancelTurn{}))
}

func TestEveryGuestLevelRefusesTheNeverListAndForeignEnvelope(t *testing.T) {
	f := sharing(t)
	for _, level := range []apppb.ShareLevel{apppb.ShareLevel_SHARE_LEVEL_VIEW, apppb.ShareLevel_SHARE_LEVEL_MESSAGE, apppb.ShareLevel_SHARE_LEVEL_APPROVE} {
		q := whole(level)
		if level == apppb.ShareLevel_SHARE_LEVEL_APPROVE {
			q.ExpiresMs = time.Now().Add(time.Hour).UnixMilli()
		}
		_, p := f.invite(t, q)
		for _, name := range []string{"session.update", "session.archive", "session.compact", "process.stop", "process.start", "session.create", "session.unarchive", "project.add", "provider.save"} {
			refused(t, "forbidden", f.command(p, name, &apppb.SendMessage{Text: "forbidden"}))
		}
		foreign := p
		foreign.Guest = &keywire.GuestPeer{Share: [16]byte{10}, Network: p.Guest.Network, Grant: p.Guest.Grant}
		refused(t, "forbidden", f.command(foreign, "session.send", &apppb.SendMessage{Text: "foreign"}))
	}
}

func TestInviteOnlyGuestNeverMatchesZeroNamespace(t *testing.T) {
	f := sharing(t)
	p := keywire.Peer{Role: keywire.RoleGuest, Guest: &keywire.GuestPeer{}}
	// Even a synthetic row at zero must not turn an invite connection into a share.
	must(t, f.Put(f.ctx, "shares", strings.TrimPrefix(prefix(p), "share/"), &apppb.Share{Id: make([]byte, 16), State: apppb.ShareState_SHARE_STATE_ACTIVE}))
	_, err := f.ReadGuestEntities(f.ctx, p, prefix(p), 0, 10, 1<<20)
	refused(t, "forbidden", err)
	_, err = f.ReadGuestLog(f.ctx, p, prefix(p)+"/transcript", 0, 10, 1<<20)
	refused(t, "forbidden", err)
	_, _, err = f.ReadGuestBlob(f.ctx, p, prefix(p)+"/image")
	refused(t, "forbidden", err)
	_, err = f.GuestBlobSink(f.ctx, p, prefix(p)+"/upload")
	refused(t, "forbidden", err)
	refused(t, "forbidden", f.command(p, "session.send", &apppb.SendMessage{Text: "no share"}))
}

// Sending a queued message now while another's turn runs steers that
// turn: a guest may only as they may steer it, by level or by owning it;
// dropping their own stays theirs.
func TestGuestSendsNowOnlyIntoATurnTheyMaySteer(t *testing.T) {
	f := sharing(t)
	_, message := f.invite(t, whole(apppb.ShareLevel_SHARE_LEVEL_MESSAGE))
	approving := whole(apppb.ShareLevel_SHARE_LEVEL_APPROVE)
	approving.ExpiresMs = time.Now().Add(time.Hour).UnixMilli()
	_, approve := f.invite(t, approving)
	var s apppb.Session
	must(t, f.Get(f.ctx, "sessions", sessionID, &s))
	s.State = apppb.SessionState_SESSION_STATE_RUNNING
	must(t, f.Put(f.ctx, "sessions", sessionID, &s))
	must(t, f.command(message, "session.send", &apppb.SendMessage{Text: "mine"}))
	mine := f.queue(t)[0].GetId()
	refused(t, "forbidden", f.command(message, "session.send", &apppb.SendMessage{Text: "steer", Steer: true}))
	refused(t, "forbidden", f.command(message, "queue.remove", &apppb.Unqueue{Id: mine, Run: true}))
	must(t, f.command(approve, "session.send", &apppb.SendMessage{Text: "theirs"}))
	theirs := f.queue(t)[1].GetId()
	must(t, f.command(approve, "queue.remove", &apppb.Unqueue{Id: theirs, Run: true}))
	if q := f.queue(t); len(q) != 2 || q[0].GetId() != theirs {
		t.Fatalf("queue %v", q)
	}
	must(t, f.command(message, "queue.remove", &apppb.Unqueue{Id: mine}))
}
