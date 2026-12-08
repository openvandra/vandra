package app

import (
	"bytes"
	"context"
	"strings"
	"time"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	// defaultEventPage and maxEventPage bound the events a read answers,
	// eventPageBytes their size, and maxEventScan those it looks at,
	// matching or not.
	defaultEventPage = 100
	maxEventPage     = 256
	eventPageBytes   = 256 << 10
	maxEventScan     = 1024
	// maxEventWatch bounds a watch query, inside keywire's query timeout.
	maxEventWatch = 8 * time.Second
	// maxFilterTerms and maxFilterTerm bound a filter.
	maxFilterTerms = 32
	maxFilterTerm  = 1 << 10
)

// eventReader is who reads events: a device, or a session's agent.
type eventReader struct {
	peer    *keywire.Peer
	session string
}

// mayRead says whether r may read e: the one place events are filtered
// for their reader. A member device or a session of the Node reads every
// event, as each reads every session.
func (r eventReader) mayRead(_ *apppb.Event) bool {
	return r.session != "" || r.peer != nil && r.peer.Role == keywire.RoleMember
}

// eventMatches says whether e passes f.
func eventMatches(f *apppb.EventFilter, e *apppb.Event) bool {
	if len(f.GetTypes()) > 0 && !anyOf(f.GetTypes(), func(t string) bool {
		return t == e.GetType() || strings.HasSuffix(t, ".") && strings.HasPrefix(e.GetType(), t)
	}) {
		return false
	}
	if len(f.GetSubjects()) > 0 && !anyOf(f.GetSubjects(), func(s string) bool {
		return e.GetSubject() == s || strings.HasPrefix(e.GetSubject(), s+"/")
	}) {
		return false
	}
	if len(f.GetProjects()) > 0 && !anyOf(f.GetProjects(), func(p string) bool { return p == e.GetProject() }) {
		return false
	}
	return true
}

func anyOf(xs []string, f func(string) bool) bool {
	for _, x := range xs {
		if f(x) {
			return true
		}
	}
	return false
}

func validFilter(f *apppb.EventFilter) bool {
	for _, terms := range [][]string{f.GetTypes(), f.GetSubjects(), f.GetProjects()} {
		if len(terms) > maxFilterTerms {
			return false
		}
		for _, t := range terms {
			if t == "" || len(t) > maxFilterTerm {
				return false
			}
		}
	}
	return true
}

// readEvents answers q for r, and says whether it read up to the log's
// head, rather than stopping at a bound.
func (a *App) readEvents(ctx context.Context, r eventReader, q *apppb.ReadEvents) (*apppb.EventPage, bool, error) {
	if !validFilter(q.GetFilter()) || q.GetLimit() > maxEventPage {
		return nil, false, invalid("a filter holds at most 32 terms of each kind, each 1 to 1024 bytes, and a page 256 events")
	}
	limit := int(q.GetLimit())
	if limit == 0 {
		limit = defaultEventPage
	}
	l, err := a.eventLog(ctx)
	if err != nil {
		return nil, false, err
	}
	page := &apppb.EventPage{}
	from := l.GetHead()
	switch c := q.GetCursor(); {
	case q.GetOldest():
		from = l.GetFloor()
	case c == nil:
	case !bytes.Equal(c.GetEpoch(), l.GetEpoch()):
		page.Restarted, from = true, l.GetFloor()
	case c.GetSeq() > l.GetHead():
		return nil, false, invalid("the cursor is past the log's head")
	case c.GetSeq() < l.GetFloor():
		page.Missed, from = l.GetFloor()-c.GetSeq(), l.GetFloor()
	default:
		from = c.GetSeq()
	}
	seq, size := from, 0
	for scanned := 0; seq < l.GetHead() && len(page.Events) < limit && scanned < maxEventScan && size < eventPageBytes; scanned++ {
		row, ok, err := a.srv.Get(ctx, eventsName, eventID(seq))
		if err != nil {
			return nil, false, err
		}
		seq++
		if !ok {
			// Trimmed since the log was read.
			page.Missed++
			continue
		}
		e := &apppb.Event{}
		if err := proto.Unmarshal(row.Data, e); err != nil {
			return nil, false, err
		}
		a.served(e)
		if r.mayRead(e) && eventMatches(q.GetFilter(), e) {
			page.Events = append(page.Events, e)
			size += len(row.Data)
		}
	}
	page.Next = &apppb.EventCursor{Epoch: l.GetEpoch(), Seq: seq}
	return page, seq >= l.GetHead(), nil
}

// served fills in what the log stores in short.
func (a *App) served(e *apppb.Event) {
	if e.GetSubject() == "" && e.GetSession() != "" {
		e.Subject = a.sessionURI(e.GetSession())
	}
}

// eventLog reads where the log stands; a log no event was written to yet
// is made now, so that cursors taken on it hold.
func (a *App) eventLog(ctx context.Context) (*apppb.EventLog, error) {
	row, ok, err := a.srv.Get(ctx, eventLogName, eventLogRow)
	if err != nil {
		return nil, err
	}
	if ok {
		l := &apppb.EventLog{}
		return l, proto.Unmarshal(row.Data, l)
	}
	var l *apppb.EventLog
	err = a.srv.Update(ctx, func(tx state.Tx) error {
		var err error
		if l, err = loadEventLog(tx); err != nil {
			return err
		}
		b, err := proto.Marshal(l)
		if err != nil {
			return err
		}
		return tx.Put(eventLogName, eventLogRow, b)
	})
	return l, err
}

// watchEvents answers q once it has events for r, the cursor is told it
// lost some, or until passes; then with what it has.
func (a *App) watchEvents(ctx context.Context, r eventReader, q *apppb.ReadEvents, until time.Time) (*apppb.EventPage, error) {
	timer := time.NewTimer(time.Until(until))
	defer timer.Stop()
	q = proto.CloneOf(q)
	for {
		changed := a.events.changed()
		page, whole, err := a.readEvents(ctx, r, q)
		if err != nil || len(page.GetEvents()) > 0 || page.GetRestarted() || page.GetMissed() > 0 {
			return page, err
		}
		q.Cursor, q.Oldest = page.GetNext(), false
		if !whole {
			continue
		}
		select {
		case <-changed:
		case <-timer.C:
			return page, nil
		case <-ctx.Done():
			return nil, context.Cause(ctx)
		}
	}
}

// eventQuery serves "events.read", and "events.watch" if watch.
type eventQuery struct {
	a     *App
	watch bool
}

func (q eventQuery) Query(ctx context.Context, peer keywire.Peer, args []byte) ([]byte, error) {
	r := eventReader{peer: &peer}
	var page *apppb.EventPage
	var err error
	if q.watch {
		w := &apppb.WatchEvents{}
		if proto.Unmarshal(args, w) != nil {
			return nil, invalid("malformed watch")
		}
		wait := time.Duration(w.GetTimeoutMs()) * time.Millisecond
		if wait <= 0 || wait > maxEventWatch {
			wait = maxEventWatch
		}
		page, err = q.a.watchEvents(ctx, r, w.GetRead(), time.Now().Add(wait))
	} else {
		read := &apppb.ReadEvents{}
		if proto.Unmarshal(args, read) != nil {
			return nil, invalid("malformed read")
		}
		page, _, err = q.a.readEvents(ctx, r, read)
	}
	if err != nil {
		return nil, err
	}
	return proto.Marshal(page)
}
