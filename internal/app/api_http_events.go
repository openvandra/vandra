package app

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/encoding/protojson"
)

const (
	defaultEventBatch = 100
	maxEventBatch     = 500
)

// eventHeartbeat is how often a quiet stream is sent a comment, and its
// token looked at; maxEventStream is how long one stream lasts, its
// reader resuming with Last-Event-ID. Both are variables for tests.
var (
	eventHeartbeat = 15 * time.Second
	maxEventStream = time.Hour
)

// eventWriteTimeout bounds each write to a stream: a reader that stops
// reading is cut off; a variable for tests.
var eventWriteTimeout = 10 * time.Second

// serveEvents answers token t the events its scope reaches, from the
// cursor it gives (query cursor, or Last-Event-ID), or from the feed's
// start: as a JSON batch,
//
//	{"events": [...], "cursor": "...", "reset": false, "missed": 0}
//
// or, to a caller that accepts text/event-stream, as a stream of
//
//	id: <cursor>
//	event: <type>
//	data: <the event as JSON>
//
// with a comment line each 15 seconds while nothing happens, and an
// event "reset" when the cursor named another feed or entries past it
// were dropped: what the caller holds may then miss some.
func (a *App) serveEvents(w http.ResponseWriter, r *http.Request, t *apppb.Token) {
	stream := strings.Contains(r.Header.Get("Accept"), "text/event-stream")
	ctx, cancel := context.WithCancelCause(r.Context())
	defer cancel(nil)
	// As a call does (serveCall): a slot first, then a record.
	done, ok := a.tokenCalls.begin(t.GetId(), stream, func() { cancel(errTokenRevoked) })
	if !ok {
		apiError(ctx, w, http.StatusTooManyRequests, "busy", "the token has as many calls under way as it may")
		return
	}
	defer done()
	call := &apppb.TokenCall{Method: eventsFeed, Address: r.RemoteAddr}
	defer func() { a.recordTokenCall(context.WithoutCancel(r.Context()), t, call) }()
	from := r.URL.Query().Get("cursor")
	if id := r.Header.Get("Last-Event-ID"); id != "" {
		from = id
	}
	var at *state.FeedCursor
	if from != "" {
		c, ok := parseFeedCursor(from)
		if !ok {
			call.Outcome = apiError(ctx, w, http.StatusBadRequest, "invalid", "cursor is not one the API gave")
			return
		}
		at = &c
	}
	call.Outcome = "ok"
	if !stream {
		call.Outcome = a.eventBatch(ctx, w, r, t, at)
		return
	}
	call.Outcome = a.eventStream(ctx, w, t, at)
}

// streamEnd is how a stream whose context ended, ctx, ended: its token
// revoked, its caller gone, its token expired at the stream's end, or its
// time up.
func streamEnd(ctx context.Context, expired bool) string {
	switch cause := context.Cause(ctx); {
	case errors.Is(cause, errTokenRevoked):
		return "unauthenticated"
	case errors.Is(cause, context.DeadlineExceeded) && expired:
		return "expired"
	case errors.Is(cause, context.DeadlineExceeded):
		return "timeout"
	}
	return "disconnected"
}

// eventBatch answers a batch of events, and what came of it (writeJSON).
func (a *App) eventBatch(ctx context.Context, w http.ResponseWriter, r *http.Request, t *apppb.Token, at *state.FeedCursor) string {
	limit := defaultEventBatch
	if l, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && l > 0 {
		limit = min(l, maxEventBatch)
	}
	b, err := a.srv.ReadFeed(ctx, eventsFeed, at, limit)
	if err != nil {
		status, code, msg := apiFailure(err)
		return apiError(ctx, w, status, code, msg)
	}
	var events []string
	for _, entry := range b.Entries {
		if e, ok := a.eventFor(ctx, t, entry); ok {
			events = append(events, e.json)
		}
	}
	return writeJSON(ctx, w, fmt.Appendf(nil, `{"events":[%s],"cursor":%q,"reset":%t,"missed":%d}`,
		strings.Join(events, ","), feedCursorString(b.Cursor), b.Reset, b.Missed))
}

// eventStream streams events to token t from at until the stream ends,
// and answers how it ended, as a call's record says it.
func (a *App) eventStream(ctx context.Context, w http.ResponseWriter, t *apppb.Token, at *state.FeedCursor) string {
	// A stream ends with its time, or when its token expires, whichever
	// comes first: none is sent past the token's end.
	end := time.Now().Add(maxEventStream)
	exp := time.UnixMilli(t.GetExpiresMs())
	expires := exp.Before(end)
	if expires {
		end = exp
	}
	ctx, cancel := context.WithDeadline(ctx, end)
	defer cancel()
	sub, err := a.srv.SubscribeFeed(ctx, eventsFeed, at)
	if err != nil {
		status, code, msg := apiFailure(err)
		return apiError(ctx, w, status, code, msg)
	}
	defer func() { _ = sub.Close() }()
	rc := http.NewResponseController(w)
	// A stream's end, by revocation or its time, cuts off a write it
	// is blocked in: the deadline moves to now.
	defer context.AfterFunc(ctx, func() { _ = rc.SetWriteDeadline(time.Now()) })()
	// cutOff says a write failed but for the stream's own end (its token
	// revoked, its time up): net/http then ends the request's context
	// too, which must not pass for the caller going away. A caller that
	// goes away in the middle of a write is so recorded as cut off.
	cutOff := false
	// ended is how the stream ended once a write did not go: the write
	// was cut off, or else its context ended.
	ended := func() string {
		if cutOff || ctx.Err() == nil {
			return "cut_off"
		}
		return streamEnd(ctx, expires)
	}
	send := func(write func() error) bool {
		_ = rc.SetWriteDeadline(time.Now().Add(eventWriteTimeout))
		if ctx.Err() != nil {
			return false
		}
		if write() != nil || rc.Flush() != nil {
			cause := context.Cause(ctx)
			cutOff = !errors.Is(cause, errTokenRevoked) && !errors.Is(cause, context.DeadlineExceeded)
			return false
		}
		return true
	}
	w.Header().Set("Content-Type", "text/event-stream")
	if !send(func() error { w.WriteHeader(http.StatusOK); return nil }) {
		return ended()
	}
	batches := make(chan state.FeedBatch)
	go func() {
		defer close(batches)
		for {
			b, err := sub.Next(ctx)
			if err != nil {
				return
			}
			select {
			case batches <- b:
			case <-ctx.Done():
				return
			}
		}
	}()
	beat := time.NewTicker(eventHeartbeat)
	defer beat.Stop()
	for {
		select {
		case <-ctx.Done():
			return streamEnd(ctx, expires)
		case <-beat.C:
			// A token revoked ends its streams at once (tokenCalls), one
			// that expires at its end (the deadline above); one whose
			// device left the Network, by the next beat.
			if _, live := a.keptToken(ctx, t.GetId()); !live {
				if ctx.Err() != nil {
					return streamEnd(ctx, expires)
				}
				return "unauthenticated"
			}
			if !send(func() error { _, err := fmt.Fprint(w, ": ping\n\n"); return err }) {
				return ended()
			}
		case b, ok := <-batches:
			if !ok {
				if ctx.Err() != nil {
					return streamEnd(ctx, expires)
				}
				return "internal"
			}
			if !send(func() error { return a.writeEvents(ctx, w, t, b) }) {
				return ended()
			}
		}
	}
}

func (a *App) writeEvents(ctx context.Context, w http.ResponseWriter, t *apppb.Token, b state.FeedBatch) error {
	if b.Reset || b.Missed > 0 {
		if _, err := fmt.Fprintf(w, "event: reset\ndata: {\"missed\":%d}\n\n", b.Missed); err != nil {
			return err
		}
	}
	for _, entry := range b.Entries {
		e, ok := a.eventFor(ctx, t, entry)
		if !ok {
			continue
		}
		// Each event's id is the place just past it, so a reader cut off
		// mid-batch resumes from there.
		cursor := feedCursorString(state.FeedCursor{Epoch: b.Cursor.Epoch, Seq: entry.Seq})
		if _, err := fmt.Fprintf(w, "id: %s\nevent: %s\ndata: %s\n\n", cursor, e.typ, e.json); err != nil {
			return err
		}
	}
	// Entries the scope withheld move the place on too.
	_, err := fmt.Fprintf(w, "id: %s\n\n", feedCursorString(b.Cursor))
	return err
}

// eventFor is entry as JSON for token t, if t's scope reaches it: an
// event of a session in it, or, for a token of the Node or the Network,
// of its agents and the Node; never of its devices and pairings.
func (a *App) eventFor(ctx context.Context, t *apppb.Token, entry state.FeedEntry) (tokenEvent, bool) {
	e, err := eventOf(entry)
	if err != nil || !a.eventInScope(ctx, t.GetScope(), e) {
		return tokenEvent{}, false
	}
	b, err := protojson.Marshal(e)
	if err != nil {
		return tokenEvent{}, false
	}
	return tokenEvent{typ: e.GetType(), json: string(b)}, true
}

type tokenEvent struct{ typ, json string }

// eventInScope says whether scope reaches e: an event of a session the
// scope reaches, judged as a read of that session is (scopeReaches), or,
// for a scope of the Node or the Network, of its agents and the Node;
// never of its devices and pairings.
func (a *App) eventInScope(ctx context.Context, scope *apppb.TokenScope, e *apppb.Event) bool {
	if strings.HasPrefix(e.GetType(), "device.") || strings.HasPrefix(e.GetType(), "pairing.") {
		return false
	}
	switch scope.GetKind().(type) {
	case *apppb.TokenScope_Network, *apppb.TokenScope_Node:
		return true
	}
	if e.GetSession() == "" {
		return false
	}
	s, ok := a.storedSession(ctx, e.GetSession())
	return ok && scopeReaches(scope, s)
}

// feedCursorString is c as the API gives it: the feed's epoch and a
// place in it.
func feedCursorString(c state.FeedCursor) string {
	return hex.EncodeToString(c.Epoch[:]) + "." + strconv.FormatUint(c.Seq, 10)
}

func parseFeedCursor(s string) (state.FeedCursor, bool) {
	epoch, seq, ok := strings.Cut(s, ".")
	e, err := hex.DecodeString(epoch)
	n, err2 := strconv.ParseUint(seq, 10, 64)
	if !ok || err != nil || err2 != nil || len(e) != 16 {
		return state.FeedCursor{}, false
	}
	return state.FeedCursor{Epoch: [16]byte(e), Seq: n}, true
}
