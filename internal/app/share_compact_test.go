package app_test

import (
	"bytes"
	"testing"

	"github.com/openvandra/vandra/internal/apppb"
)

func TestGuestCompactionQueuesOnlyForManage(t *testing.T) {
	f, manager := managed(t)
	s := &apppb.Session{}
	must(t, f.Get(f.ctx, "sessions", sessionID, s))
	s.State = apppb.SessionState_SESSION_STATE_RUNNING
	must(t, f.Put(f.ctx, "sessions", sessionID, s))
	_, message := f.invite(t, whole(apppb.ShareLevel_SHARE_LEVEL_MESSAGE))
	refused(t, "forbidden", f.command(message, "session.compact", &apppb.CompactSession{}))
	// A guest's typed command stays a message, as it does when idle.
	must(t, f.command(message, "session.send", &apppb.SendMessage{Text: "/compact"}))
	must(t, f.command(manager, "session.compact", &apppb.CompactSession{}))
	must(t, f.Get(f.ctx, "sessions", sessionID, s))
	q := f.queue(t)
	if len(q) != 4 || q[2].GetText() != "/compact" || q[2].GetCommand() != nil {
		t.Fatalf("guest message %v", q)
	}
	if q[3].GetCommand().GetCompact() == nil || !bytes.Equal(q[3].GetGuest().GetShare(), manager.Guest.Share[:]) {
		t.Fatalf("queued compaction %v", q[3])
	}
	refused(t, "forbidden", f.command(message, "queue.remove", &apppb.Unqueue{Id: q[3].GetId()}))
	must(t, f.command(manager, "queue.remove", &apppb.Unqueue{Id: q[3].GetId()}))
}

func TestManageGuestCanRepeatSelectedCompactionRun(t *testing.T) {
	f, manager := managed(t)
	_, message := f.invite(t, whole(apppb.ShareLevel_SHARE_LEVEL_MESSAGE))
	must(t, f.command(manager, "session.send", &apppb.SendMessage{Text: "first"}))
	// A device queued the urgent request. A guest can only observe its selection.
	must(t, f.Enqueue(f.ctx, sessionID, &apppb.QueuedMessage{Priority: "urgent", Command: &apppb.QueuedCommand{Kind: &apppb.QueuedCommand_Compact{Compact: &apppb.CompactSession{SessionId: sessionID, Priority: "urgent"}}}}))
	id := f.queue(t)[2].Id
	run := &apppb.Unqueue{Id: id, Run: true}
	must(t, f.command(manager, "turn.cancel", &apppb.CancelTurn{}))
	must(t, f.command(manager, "queue.remove", run))
	refused(t, "forbidden", f.command(message, "queue.remove", run))
	must(t, f.command(manager, "queue.remove", run))
	if f.starting(t).GetId() != id || len(f.queue(t)) != 2 {
		t.Fatalf("unexpected starting entry %v", f.starting(t))
	}
}

func TestRestrictedManageGuestCannotReuseOwnerCompaction(t *testing.T) {
	f, manager := managed(t)
	owner := &apppb.QueuedMessage{Command: &apppb.QueuedCommand{Kind: &apppb.QueuedCommand_Compact{
		Compact: &apppb.CompactSession{SessionId: sessionID},
	}}}
	must(t, f.Enqueue(f.ctx, sessionID, owner))
	agent := &apppb.Agent{}
	must(t, f.Get(f.ctx, "agents", "fake", agent))
	agent.Restrictions = &apppb.AgentRestrictions{Restricted: true, Allowed: []apppb.AgentUse{apppb.AgentUse_AGENT_USE_PERSON}}
	must(t, f.Put(f.ctx, "agents", "fake", agent))
	refused(t, "forbidden", f.command(manager, "session.compact", &apppb.CompactSession{}))
	if q := f.queue(t); len(q) != 3 || q[2].Id != owner.Id || f.starting(t) != nil {
		t.Fatalf("guest consumed owner's compaction: %v", q)
	}
}
