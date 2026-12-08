package app

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// readAs reads events as peer would through the query.
func (f *fixture) readAs(peer keywire.Peer, q *apppb.ReadEvents) (*apppb.EventPage, error) {
	f.t.Helper()
	args, err := proto.Marshal(q)
	if err != nil {
		f.t.Fatal(err)
	}
	b, err := eventQuery{a: f.app}.Query(f.ctx, peer, args)
	if err != nil {
		return nil, err
	}
	page := &apppb.EventPage{}
	return page, proto.Unmarshal(b, page)
}

func (f *fixture) readEvents(q *apppb.ReadEvents) *apppb.EventPage {
	f.t.Helper()
	page, err := f.readAs(keywire.Peer{Role: keywire.RoleMember}, q)
	if err != nil {
		f.t.Fatal(err)
	}
	return page
}

func types(page *apppb.EventPage) []string {
	var out []string
	for _, e := range page.GetEvents() {
		out = append(out, e.GetType())
	}
	return out
}

// A turn is in the log as it ran, its end caused by its start, and a
// watch from before it wakes with it.
func TestTurnIsInTheLog(t *testing.T) {
	f := newFixture(t)
	create(f)
	from := f.readEvents(&apppb.ReadEvents{}).GetNext()
	watched := make(chan *apppb.EventPage, 1)
	go func() {
		page, _ := f.app.watchEvents(f.ctx, eventReader{session: sid}, &apppb.ReadEvents{Cursor: from,
			Filter: &apppb.EventFilter{Types: []string{"turn."}}}, time.Now().Add(time.Minute))
		watched <- page
	}()
	f.must("session.send", send("hello"))
	f.started("hello")
	f.agent.release <- nil
	f.waitIdle(sid)

	if got := types(<-watched); len(got) == 0 || got[0] != "turn.started" {
		t.Fatalf("watch woke with %v", got)
	}
	page := f.readEvents(&apppb.ReadEvents{Cursor: from})
	if got := types(page); !slices.Equal(got, []string{"message.received", "turn.started", "turn.ended"}) {
		t.Fatalf("events %v", got)
	}
	started, ended := page.GetEvents()[1], page.GetEvents()[2]
	if ended.GetTurnEnded().GetOutcome() != apppb.TurnEnd_TURN_END_COMPLETED || ended.GetCause() != f.app.eventURI(started.GetSeq()) ||
		ended.GetSubject() != f.app.sessionURI(sid) {
		t.Fatalf("turn.ended %v", ended)
	}
	if again := f.readEvents(&apppb.ReadEvents{Cursor: page.GetNext()}); len(again.GetEvents()) != 0 {
		t.Fatalf("read on past the head: %v", types(again))
	}
}

// An event of a change that is not committed is not written either.
func TestEventGoesWithItsTransaction(t *testing.T) {
	f := newFixture(t)
	create(f)
	from := f.readEvents(&apppb.ReadEvents{}).GetNext()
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
	if page := f.readEvents(&apppb.ReadEvents{Cursor: from}); len(page.GetEvents()) != 0 || page.GetNext().GetSeq() != from.GetSeq() {
		t.Fatalf("an event of a change undone: %v", types(page))
	}
}

// A cursor older than the log's floor, or of another log, is told so and
// reads on from the floor.
func TestCursorBehindTheFloorIsTold(t *testing.T) {
	bounds := eventBounds
	eventBounds.count = 2
	t.Cleanup(func() { eventBounds = bounds })
	f := newFixture(t)
	first := f.readEvents(&apppb.ReadEvents{}).GetNext()
	create(f)
	for _, title := range []string{"a", "b", "c", "d"} {
		f.must("session.rename", &apppb.RenameSession{SessionId: sid, Title: title})
	}
	page := f.readEvents(&apppb.ReadEvents{Cursor: first})
	if page.GetMissed() == 0 || len(page.GetEvents()) != 2 || page.GetEvents()[0].GetSeq() != first.GetSeq()+page.GetMissed() {
		t.Fatalf("behind the floor: missed %d, %v", page.GetMissed(), types(page))
	}
	other := &apppb.EventCursor{Epoch: make([]byte, 16), Seq: first.GetSeq()}
	if page := f.readEvents(&apppb.ReadEvents{Cursor: other}); !page.GetRestarted() || len(page.GetEvents()) != 2 {
		t.Fatalf("another log's cursor: %v", page)
	}
}

// Only members read events, within the bounds of a read.
func TestEventReadsAreBounded(t *testing.T) {
	f := newFixture(t)
	create(f)
	guest := keywire.Peer{Role: keywire.RoleGuest}
	if page, err := f.readAs(guest, &apppb.ReadEvents{Oldest: true}); err != nil || len(page.GetEvents()) != 0 {
		t.Fatalf("a guest read %v, %v", types(page), err)
	}
	member := keywire.Peer{Role: keywire.RoleMember}
	head := f.readEvents(&apppb.ReadEvents{}).GetNext()
	past := &apppb.EventCursor{Epoch: head.GetEpoch(), Seq: head.GetSeq() + 1}
	terms := make([]string, maxFilterTerms+1)
	for i := range terms {
		terms[i] = "turn."
	}
	for _, q := range []*apppb.ReadEvents{
		{Cursor: past},
		{Limit: maxEventPage + 1},
		{Filter: &apppb.EventFilter{Types: terms}},
	} {
		var r *state.Rejection
		if _, err := f.readAs(member, q); !errors.As(err, &r) || r.Code != "invalid" {
			t.Fatalf("%v: %v", q, err)
		}
	}
}

// A save reports exactly the settings it changed, and nothing for a
// change of anything else.
func TestSessionUpdatedNamesWhatChanged(t *testing.T) {
	f := newFixture(t)
	create(f)
	from := f.readEvents(&apppb.ReadEvents{}).GetNext()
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
	page := f.readEvents(&apppb.ReadEvents{Cursor: from})
	if len(page.GetEvents()) != 1 || !slices.Equal(page.GetEvents()[0].GetSessionUpdated().GetFields(), []string{"model", "router"}) {
		t.Fatalf("updates %v", page.GetEvents())
	}
}
