package app

import (
	"errors"
	"testing"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/uri"
	"github.com/openvandra/vandra/internal/apppb"
)

func TestNoticeWaitsForActiveSlot(t *testing.T) {
	f := newFixture(t)
	f.app.SessionLimits.MaxActive = 1
	create(f)
	_, child := f.tempProject()
	f.must("session.send", &apppb.SendMessage{SessionId: child, Text: "working"})
	f.started("working")
	id := uri.NewID().String()
	in := &apppb.Inbound{Session: sid, From: &apppb.MessageParty{Uri: f.app.sessionURI(child)}, Kind: apppb.MessageKind_MESSAGE_KIND_NOTICE, Text: "notice", Uri: f.app.messageURI(child, id)}
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error { return f.app.hand(tx, id, in) }); err != nil {
		t.Fatal(err)
	}
	f.agent.release <- nil
	f.waitIdle(child)
	f.started(envelope(in, false))
	f.agent.release <- nil
	f.waitIdle(sid)
}

func TestReturnTakenReleasesRejectedReply(t *testing.T) {
	f := newFixture(t)
	create(f)
	_, child := f.tempProject()
	f.edit(sid, func(s *apppb.Session) { s.Agent = "offline" })
	m := &apppb.Message{Id: uri.NewID().String(), Session: sid, Kind: apppb.MessageKind_MESSAGE_KIND_ASK, Status: apppb.MessageStatus_MESSAGE_STATUS_REPLIED, Taken: true, Reply: "result", ReplyUri: f.app.messageURI(child, uri.NewID().String()), Target: &apppb.MessageParty{Uri: f.app.sessionURI(child)}}
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error { return f.app.saveMessage(tx, m) }); err != nil {
		t.Fatal(err)
	}
	err := f.app.returnTaken(f.ctx, &waiter{session: sid, asks: map[string]string{m.Id: m.Target.Uri}})
	var r *state.Rejection
	if !errors.As(err, &r) || r.Code != "unavailable" {
		t.Fatalf("expected unavailable, got %v", err)
	}
	got, err := f.app.message(f.ctx, m.Id)
	if err != nil || got.Taken || got.Reply != m.Reply {
		t.Fatalf("reply stuck: %v %v", got, err)
	}
}

func TestSleepingRetryReleasesSlot(t *testing.T) {
	f := newFixture(t)
	f.app.SessionLimits.MaxActive = 1
	create(f)
	_, other := f.tempProject()
	f.must("session.send", &apppb.SendMessage{SessionId: sid, Text: "first"})
	f.started("first")
	f.agent.release <- nil
	f.waitIdle(sid)
	f.edit(sid, func(s *apppb.Session) {
		s.Retry = &apppb.Retry{Limit: true, AtMs: time.Now().Add(time.Hour).UnixMilli()}
	})
	f.must("session.send", &apppb.SendMessage{SessionId: other, Text: "next"})
	f.started("next")
	f.agent.release <- nil
	f.waitIdle(other)
}

func TestSettleUnderLoad(t *testing.T) {
	f := newFixture(t)
	f.app.SessionLimits.MaxActive = 1
	create(f)
	_, child := f.tempProject()
	f.must("session.send", &apppb.SendMessage{SessionId: child, Text: "working"})
	f.started("working")
	for _, kind := range []apppb.MessageKind{apppb.MessageKind_MESSAGE_KIND_NOTICE, apppb.MessageKind_MESSAGE_KIND_REPLY} {
		m := &apppb.Message{Id: uri.NewID().String(), Session: sid, Kind: apppb.MessageKind_MESSAGE_KIND_ASK, Status: apppb.MessageStatus_MESSAGE_STATUS_DELIVERED, To: f.app.sessionURI(child), Target: &apppb.MessageParty{Uri: f.app.sessionURI(child)}}
		in := &apppb.Inbound{From: m.Target, Kind: kind, Text: "result", Uri: f.app.messageURI(child, uri.NewID().String()), ReplyTo: f.app.messageURI(sid, m.Id)}
		if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
			if err := f.app.saveMessage(tx, m); err != nil {
				return err
			}
			return f.app.settle(tx, in)
		}); err != nil {
			t.Fatal(err)
		}
		got, err := f.app.message(f.ctx, m.Id)
		if err != nil || got.Taken {
			t.Fatalf("ask: %v %v", got, err)
		}
		if kind == apppb.MessageKind_MESSAGE_KIND_NOTICE {
			if got.Error != "result" || len(f.queue(sid)) != 0 {
				t.Fatal("failure notice did not settle in place")
			}
			continue
		}
		if got.Reply != "result" || len(f.queue(sid)) != 1 {
			t.Fatal("late result was lost")
		}
		f.agent.release <- nil
		f.waitIdle(child)
		f.started(envelope(in, false))
		f.agent.release <- nil
		f.waitIdle(sid)
	}
}
