package app

import (
	"context"
	"crypto/rand"
	"fmt"
	"time"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// The event log: events by seq in eventsName, where it stands in
// eventLogName. Both are the Node's own and reach no peer: devices read
// events through the queries, which filter them for each.
const (
	eventsName   = "events"
	eventLogName = "event-log"
	eventLogRow  = "log"
)

// eventBounds bound the log: past count events, or for those older than
// age, the oldest go first, at most trimStep with each event written.
var eventBounds = struct {
	count    uint64
	age      time.Duration
	trimStep int
}{count: 100_000, age: 30 * 24 * time.Hour, trimStep: 8}

func eventID(seq uint64) string { return fmt.Sprintf("%016x", seq) }

func loadEventLog(tx state.Tx) (*apppb.EventLog, error) {
	b, ok, err := tx.Get(eventLogName, eventLogRow)
	if err != nil {
		return nil, err
	}
	l := &apppb.EventLog{}
	if ok {
		return l, proto.Unmarshal(b, l)
	}
	l.Epoch = make([]byte, 16)
	_, _ = rand.Read(l.Epoch)
	l.Floor, l.Head = 1, 1
	return l, nil
}

func loadEvent(tx state.Tx, seq uint64) (*apppb.Event, bool, error) {
	b, ok, err := tx.Get(eventsName, eventID(seq))
	if err != nil || !ok {
		return nil, false, err
	}
	e := &apppb.Event{}
	return e, true, proto.Unmarshal(b, e)
}

// emit appends e to the log, in tx, the transaction of the change it
// reports, and returns its seq. Its seq, time and type are set here, and
// its actor, unless given, is whoever tx acts for.
func emit(tx state.Tx, e *apppb.Event) (uint64, error) {
	l, err := loadEventLog(tx)
	if err != nil {
		return 0, err
	}
	now := time.Now()
	e.Seq, e.AtMs, e.Type = l.GetHead(), now.UnixMilli(), eventType(e)
	if e.Actor == nil {
		e.Actor = actorOf(tx)
	}
	b, err := proto.Marshal(e)
	if err != nil {
		return 0, err
	}
	if err := tx.Put(eventsName, eventID(e.Seq), b); err != nil {
		return 0, err
	}
	l.Head++
	if _, err := trimEvents(tx, l, now, eventBounds.trimStep); err != nil {
		return 0, err
	}
	b, err = proto.Marshal(l)
	if err != nil {
		return 0, err
	}
	return e.Seq, tx.Put(eventLogName, eventLogRow, b)
}

// trimEvents drops the oldest events past the bounds, at most step, and
// says whether it dropped all it was to.
func trimEvents(tx state.Tx, l *apppb.EventLog, now time.Time, step int) (bool, error) {
	oldest := now.Add(-eventBounds.age).UnixMilli()
	for range step {
		if l.GetFloor() >= l.GetHead() {
			return true, nil
		}
		if l.GetHead()-l.GetFloor() <= eventBounds.count {
			e, ok, err := loadEvent(tx, l.GetFloor())
			if err != nil {
				return false, err
			}
			if ok && e.GetAtMs() >= oldest {
				return true, nil
			}
		}
		if err := tx.Delete(eventsName, eventID(l.GetFloor())); err != nil {
			return false, err
		}
		l.Floor++
	}
	return false, nil
}

// trimStepIdle is how many events one transaction of trimEventLog drops.
const trimStepIdle = 256

// trimEventLog drops the events past the bounds, as time passes with no
// event written to drop them.
func (a *App) trimEventLog(ctx context.Context) error {
	for done := false; !done; {
		if err := a.srv.Update(ctx, func(tx state.Tx) error {
			l, err := loadEventLog(tx)
			if err != nil {
				return err
			}
			floor := l.GetFloor()
			if done, err = trimEvents(tx, l, time.Now(), trimStepIdle); err != nil || l.GetFloor() == floor {
				return err
			}
			b, err := proto.Marshal(l)
			if err != nil {
				return err
			}
			return tx.Put(eventLogName, eventLogRow, b)
		}); err != nil {
			return err
		}
	}
	return nil
}

// eventType names e's payload.
func eventType(e *apppb.Event) string {
	switch e.GetPayload().(type) {
	case *apppb.Event_SessionCreated:
		return "session.created"
	case *apppb.Event_SessionArchived:
		return "session.archived"
	case *apppb.Event_SessionUpdated:
		return "session.updated"
	case *apppb.Event_TurnStarted:
		return "turn.started"
	case *apppb.Event_TurnEnded:
		return "turn.ended"
	case *apppb.Event_RequestOpened:
		return "request.opened"
	case *apppb.Event_RequestAnswered:
		return "request.answered"
	case *apppb.Event_MessageReceived:
		return "message.received"
	case *apppb.Event_MessageReplied:
		return "message.replied"
	}
	panic("app: an event with no payload")
}

// sessionEvent is an event of session s.
func sessionEvent(s *apppb.Session) *apppb.Event {
	return &apppb.Event{Session: s.GetId(), Project: sessionProject(s)}
}

// sessionProject is the directory of s's project, as clients group it.
func sessionProject(s *apppb.Session) string {
	if s.GetCheckout() != "" {
		return s.GetCheckout()
	}
	return s.GetCwd()
}
