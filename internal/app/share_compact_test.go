package app_test

import (
	"bytes"
	"testing"

	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

func TestGuestCompactionQueuesOnlyForManage(t *testing.T) {
	f, manager := managed(t)
	s := &apppb.Session{}
	must(t, f.Get(f.ctx, "sessions", sessionID, s))
	s.State = apppb.SessionState_SESSION_STATE_RUNNING
	must(t, f.Put(f.ctx, "sessions", sessionID, s))
	_, message := f.invite(t, whole(apppb.ShareLevel_SHARE_LEVEL_MESSAGE))
	refused(t, "forbidden", f.command(message, "share.compact", &apppb.CompactSession{}))
	// A guest's typed command stays a message, as it does when idle.
	must(t, f.command(message, "share.send", &apppb.SendMessage{Text: "/compact"}))
	must(t, f.command(manager, "share.compact", &apppb.CompactSession{}))
	must(t, f.Get(f.ctx, "sessions", sessionID, s))
	q := f.queue(t)
	if len(q) != 4 || q[2].GetText() != "/compact" || q[2].GetCommand() != nil {
		t.Fatalf("guest message %v", q)
	}
	if q[3].GetCommand().GetCompact() == nil || !bytes.Equal(q[3].GetGuest().GetShare(), manager.Guest.Share[:]) {
		t.Fatalf("queued compaction %v", q[3])
	}
	refused(t, "forbidden", f.command(message, "share.unqueue", &apppb.Unqueue{Id: q[3].GetId()}))
	must(t, f.command(manager, "share.unqueue", &apppb.Unqueue{Id: q[3].GetId()}))
}
