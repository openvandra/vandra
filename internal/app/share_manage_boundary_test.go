package app_test

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func TestManageRequiresExpiryAndWholeScope(t *testing.T) {
	f := sharing(t)
	for _, expires := range []int64{0, time.Now().Add(-time.Hour).UnixMilli(), time.Now().Add(8 * 24 * time.Hour).UnixMilli()} {
		q := whole(apppb.ShareLevel_SHARE_LEVEL_MANAGE)
		q.ExpiresMs = expires
		_, err := f.Query(f.ctx, member, "share.invite", q)
		refused(t, "invalid", err)
	}
	q := whole(apppb.ShareLevel_SHARE_LEVEL_MANAGE)
	q.ExpiresMs = time.Now().Add(7 * 24 * time.Hour).UnixMilli()
	_, p := f.invite(t, q)
	for _, scope := range []proto.Message{&apppb.ItemIds{Ids: []string{"u1"}}, &apppb.ItemRange{First: "u1", Last: "a1"}} {
		partial := proto.CloneOf(q)
		switch v := scope.(type) {
		case *apppb.ItemIds:
			partial.Scope = &apppb.CreateInvite_Pick{Pick: v}
		case *apppb.ItemRange:
			partial.Scope = &apppb.CreateInvite_Range{Range: v}
		}
		_, err := f.Query(f.ctx, member, "share.invite", partial)
		refused(t, "invalid", err)
	}
	q.Scope = &apppb.CreateInvite_From{From: "u1"}
	_, err := f.Query(f.ctx, member, "share.invite", q)
	refused(t, "invalid", err)
	for _, name := range []string{"share.fork", "session.create", "session.fork", "project.add", "project.remove", "provider.save", "provider.delete", "device.revoke", "network.rename", "share.invite"} {
		refused(t, "forbidden", f.command(p, name, &apppb.SendMessage{SessionId: otherSessionID, Text: "forbidden"}))
	}
	for _, name := range []string{"file.list", "projects", "providers", "network.rename", "share.invite", "git.branch", "worktree.list"} {
		_, err := f.Query(f.ctx, p, name, &apppb.FindFiles{})
		refused(t, "forbidden", err)
	}
}

func TestManageTurnKeepsAutomaticLevelAndCanApprove(t *testing.T) {
	f, p := managed(t)
	f.NoAskingPermission()
	ctx, cancel := context.WithCancel(f.ctx)
	t.Cleanup(func() { cancel(); f.Wait() })
	must(t, f.command(p, "session.send", &apppb.SendMessage{Text: "ask synthetic"}))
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
	if request == nil {
		t.Fatal("fake agent did not ask")
	}
	s := &apppb.Session{}
	must(t, f.Get(f.ctx, "sessions", sessionID, s))
	if s.GetPermission() != "full" || s.GetApplied().GetLevel() != "full" {
		t.Fatalf("MANAGE turn capped: %v", s.GetApplied())
	}
	if !bytes.Equal(request.GetGuest().GetShare(), p.Guest.Share[:]) {
		t.Fatal("MANAGE turn lost provenance")
	}
	// Remove queued work while the agent still waits for an answer.
	must(t, f.command(p, "queue.remove", &apppb.Unqueue{Id: 1}))
	must(t, f.command(p, "queue.remove", &apppb.Unqueue{Id: 2}))
	must(t, f.command(p, "request.answer", &apppb.AnswerRequest{RequestId: request.GetId(), OptionId: "deny"}))
	f.Wait()
}

// The queue is in the view once, not again in the session, so a queue at
// its byte bound fits the entity bound.
func TestManageViewFitsAFullQueue(t *testing.T) {
	f, p := managed(t)
	for _, q := range f.queue(t) {
		must(t, f.command(p, "queue.remove", &apppb.Unqueue{Id: q.GetId()}))
	}
	for range 16 {
		must(t, f.Enqueue(f.ctx, sessionID, &apppb.QueuedMessage{Text: strings.Repeat("x", 16<<10)}))
	}
	page, err := f.ReadGuestEntities(f.ctx, p, prefix(p), 0, 10, 1<<20)
	must(t, err)
	view := &apppb.SharedSession{}
	must(t, proto.Unmarshal(page.Rows[0].Data, view))
	if len(view.GetQueued()) != 16 {
		t.Fatalf("queued %d", len(view.GetQueued()))
	}
}

func TestManageViewRedactsAppliedPermissionError(t *testing.T) {
	f, p := managed(t)
	s := &apppb.Session{}
	must(t, f.Get(f.ctx, "sessions", sessionID, s))
	secret := "/private/node/path/secret-plugin-diagnostic"
	s.Applied = &apppb.AppliedPermission{Level: "ask", Revision: s.GetPermissionRevision(), Error: secret}
	must(t, f.Put(f.ctx, "sessions", sessionID, s))

	page, err := f.ReadGuestEntities(f.ctx, p, prefix(p), 0, 10, 1<<20)
	must(t, err)
	if len(page.Rows) != 1 {
		t.Fatalf("rows %d", len(page.Rows))
	}
	if bytes.Contains(page.Rows[0].Data, []byte(secret)) || bytes.Contains(page.Rows[0].Data, []byte("/private/node/path")) {
		t.Fatalf("guest payload leaked raw applied permission error")
	}
	view := &apppb.SharedSession{}
	must(t, proto.Unmarshal(page.Rows[0].Data, view))
	applied := view.GetSession().GetApplied()
	if applied.GetLevel() != "ask" || applied.GetRevision() != s.GetPermissionRevision() || applied.GetError() != "failed" {
		t.Fatalf("unexpected guest applied permission: %v", applied)
	}
}
