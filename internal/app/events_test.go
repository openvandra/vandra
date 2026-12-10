package app

import (
	"errors"
	"slices"
	"testing"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
)

// feed reads the events feed on from from (nil: its start) to its head.
func (f *fixture) feed(from *state.FeedCursor) ([]*apppb.Event, state.FeedBatch) {
	f.t.Helper()
	var out []*apppb.Event
	var first state.FeedBatch
	for i := 0; ; i++ {
		b, err := f.srv.ReadFeed(f.ctx, eventsFeed, from, 256)
		if err != nil {
			f.t.Fatal(err)
		}
		if i == 0 {
			first = b
		}
		for _, entry := range b.Entries {
			e, err := eventOf(entry)
			if err != nil {
				f.t.Fatal(err)
			}
			out = append(out, e)
		}
		from = &b.Cursor
		if b.Synced {
			first.Cursor = b.Cursor
			return out, first
		}
	}
}

func types(events []*apppb.Event) []string {
	var out []string
	for _, e := range events {
		out = append(out, e.GetType())
	}
	return out
}

// A turn is in the feed as it ran, after the message that started it,
// its end caused by its start.
func TestTurnIsInTheFeed(t *testing.T) {
	f := newFixture(t)
	create(f)
	_, at := f.feed(nil)
	f.must("session.send", send("hello"))
	f.started("hello")
	f.agent.release <- nil
	f.waitIdle(sid)

	events, _ := f.feed(&at.Cursor)
	if got := types(events); !slices.Equal(got, []string{"message.received", "turn.started", "turn.ended"}) {
		t.Fatalf("events %v", got)
	}
	started, ended := events[1], events[2]
	if ended.GetTurnEnded().GetOutcome() != apppb.TurnEnd_TURN_END_COMPLETED || ended.GetCause() != f.app.eventURI(started.GetSeq()) ||
		ended.GetSession() != sid || ended.GetSeq() <= started.GetSeq() || ended.GetAtMs() == 0 {
		t.Fatalf("turn.ended %v", ended)
	}
}

// An event of a change that is not committed is not appended either.
func TestEventGoesWithItsTransaction(t *testing.T) {
	f := newFixture(t)
	create(f)
	_, at := f.feed(nil)
	err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		s, err := loadSession(tx, sid)
		if err != nil {
			return err
		}
		if err := sessionArchived(tx, s); err != nil {
			return err
		}
		return errors.New("refused")
	})
	if err == nil {
		t.Fatal("committed")
	}
	if events, _ := f.feed(&at.Cursor); len(events) != 0 {
		t.Fatalf("an event of a change undone: %v", types(events))
	}
}

// A reader behind what the feed keeps is told how many it missed, and
// reads on from the oldest kept, in order.
func TestReaderBehindTheFeedIsTold(t *testing.T) {
	kept := eventRetention
	eventRetention.entries = 2
	t.Cleanup(func() { eventRetention = kept })
	f := newFixture(t)
	create(f)
	_, at := f.feed(nil)
	for _, title := range []string{"a", "b", "c", "d"} {
		f.must("session.rename", &apppb.RenameSession{SessionId: sid, Title: title})
	}
	events, b := f.feed(&at.Cursor)
	if b.Missed != 2 || len(events) != 2 || events[0].GetSessionUpdated().GetTitle() != "c" || events[1].GetSessionUpdated().GetTitle() != "d" {
		t.Fatalf("behind: missed %d, %v", b.Missed, events)
	}
}

// Only member devices may read the feed: not guests, and not other
// Nodes, which are refused over the wire.
func TestOnlyMembersReadEvents(t *testing.T) {
	for role, want := range map[keywire.Role]bool{keywire.RoleMember: true, keywire.RoleGuest: false, keywire.RoleOwner: false} {
		if got := eventVisible(keywire.Peer{Role: role}, eventsFeed, state.FeedEntry{}); got != want {
			t.Errorf("role %v sees events: %v", role, got)
		}
	}
	one, two, oneNodes, _ := newNodeFixtures(t)
	two.must("session.rename", &apppb.RenameSession{SessionId: sidA, Title: "seen?"})
	cl, err := oneNodes.Client(one.ctx, oneNodes.other.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cl.ReadFeed(one.ctx, eventsFeed, nil, 16); err == nil {
		t.Fatal("another Node read the events")
	}
	sub, err := cl.SubscribeFeed(one.ctx, eventsFeed, nil)
	if err == nil {
		defer func() { _ = sub.Close() }()
		if b, err := sub.Next(one.ctx); err == nil {
			t.Fatalf("another Node followed the events: %v", b)
		}
	}
}

// A save reports exactly the settings it changed, and nothing for a
// change of anything else.
func TestSessionUpdatedNamesWhatChanged(t *testing.T) {
	f := newFixture(t)
	create(f)
	_, at := f.feed(nil)
	save := func(change func(*apppb.Session)) {
		if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
			s, err := loadSession(tx, sid)
			if err != nil {
				return err
			}
			change(s)
			return saveSession(tx, s)
		}); err != nil {
			t.Fatal(err)
		}
	}
	save(func(s *apppb.Session) { s.ActiveMs, s.Turns = 7, 3 })
	save(func(s *apppb.Session) { s.Model, s.Router = "other", "r" })
	events, _ := f.feed(&at.Cursor)
	if len(events) != 1 || !slices.Equal(events[0].GetSessionUpdated().GetFields(), []string{"model", "router"}) {
		t.Fatalf("updates %v", events)
	}
}

// Every opened request is closed in the feed, whether answered or withdrawn.
func TestRequestClosedReportsAnsweredAndWithdrawn(t *testing.T) {
	f := newFixture(t)
	create(f)
	_, at := f.feed(nil)

	f.must("session.send", send("ask"))
	f.started("ask")
	r := f.pending()
	f.must("request.answer", answer(r.GetId(), "allow", ""))
	f.waitIdle(sid)

	events, next := f.feed(&at.Cursor)
	var closed []*apppb.RequestClosed
	for _, e := range events {
		if c := e.GetRequestClosed(); c != nil {
			closed = append(closed, c)
		}
	}
	if len(closed) != 1 || closed[0].GetRequest() != r.GetId() || closed[0].GetOutcome() != apppb.RequestOutcome_REQUEST_OUTCOME_ANSWERED {
		t.Fatalf("answered closed = %v (events %v)", closed, types(events))
	}

	f.must("session.send", send("ask"))
	f.started("ask")
	r = f.pending()
	f.must("session.cancel", &apppb.CancelTurn{SessionId: sid})
	f.waitIdle(sid)

	events, _ = f.feed(&next.Cursor)
	closed = nil
	for _, e := range events {
		if c := e.GetRequestClosed(); c != nil {
			closed = append(closed, c)
		}
	}
	if len(closed) != 1 || closed[0].GetRequest() != r.GetId() || closed[0].GetOutcome() != apppb.RequestOutcome_REQUEST_OUTCOME_WITHDRAWN {
		t.Fatalf("withdrawn closed = %v (events %v)", closed, types(events))
	}
}
