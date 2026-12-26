package app

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/encoding/protojson"
)

const (
	defaultEventBatch = 100
	maxEventBatch     = 500
)

// eventHeartbeat is how often a quiet stream is sent a comment, and its
// token looked at; maxEventStream is how long one stream lasts, its
// reader resuming with Last-Event-ID; eventRetry is the longest a stream
// waits to follow again a Node that dropped out. All are variables for
// tests.
var (
	eventHeartbeat = 15 * time.Second
	maxEventStream = time.Hour
	eventRetry     = 30 * time.Second
)

// eventWriteTimeout bounds each write to a stream: a reader that stops
// reading is cut off; a variable for tests.
var eventWriteTimeout = 10 * time.Second

// serveEvents answers token t the events its scope reaches: of every Node
// of the Network for a token of the Network (or of the one query node
// names), else of the Node its scope names; from the cursor it gives
// (query cursor, or Last-Event-ID), or from each feed's start: as a JSON
// batch,
//
//	{"events": [...], "cursor": "...", "reset": false, "missed": 0,
//	 "resets": [{"node": "<uri>", "missed": 0}], "unreachable": ["<name>"]}
//
// or, to a caller that accepts text/event-stream, as a stream of
//
//	id: <cursor>
//	event: <type>
//	data: <the event as JSON>
//
// with a comment line each 15 seconds while nothing happens; an event
// "reset", {"node": "<uri>", "missed": n}, when the cursor's place in that
// Node's feed was gone or entries past it were dropped: what the caller
// holds of it may then miss some; and an event "unreachable", {"node":
// "<uri>"}, when a Node drops out, followed again in the background. A
// cursor holds a place in each Node's feed.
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
	nodes, err := a.eventNodes(t.GetScope(), r.URL.Query().Get("node"))
	if err != nil {
		status, code, msg := apiFailure(err)
		call.Outcome = apiError(ctx, w, status, code, msg)
		return
	}
	from := r.URL.Query().Get("cursor")
	if id := r.Header.Get("Last-Event-ID"); id != "" {
		from = id
	}
	at, ok := parseEventCursor(from)
	if !ok {
		call.Outcome = apiError(ctx, w, http.StatusBadRequest, "invalid", "cursor is not one the API gave")
		return
	}
	if !stream {
		call.Outcome = a.eventBatch(ctx, w, r, t, nodes, at)
		return
	}
	call.Outcome = a.eventStream(ctx, w, t, nodes, at)
}

// eventNodes are the Nodes whose events token scope reads: the one named,
// if scope reaches it.
func (a *App) eventNodes(scope *apppb.TokenScope, named string) ([]keywire.NodeID, error) {
	nodes := a.scopeNodes(scope)
	if named == "" {
		return nodes, nil
	}
	n, err := a.tokenNode(scope, named)
	if err != nil {
		return nil, err
	}
	if !slices.Contains(nodes, n) {
		return nil, errTokenScope
	}
	return []keywire.NodeID{n}, nil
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

// readEvents reads a batch of node's feed from its place in at.
func (a *App) readEvents(ctx context.Context, node keywire.NodeID, at eventCursor, limit int) (state.FeedBatch, error) {
	from := at.of(node)
	if a.isSelf(node) {
		return a.srv.ReadFeed(ctx, eventsFeed, from, limit)
	}
	if a.Nodes == nil {
		return state.FeedBatch{}, errors.New("this Node reaches no other")
	}
	cl, err := a.Nodes.Client(ctx, node)
	if err != nil {
		return state.FeedBatch{}, err
	}
	return cl.ReadFeed(ctx, eventsFeed, from, limit)
}

// followEvents follows node's feed from its place in at.
func (a *App) followEvents(ctx context.Context, node keywire.NodeID, from *state.FeedCursor) (*state.FeedSubscription, error) {
	if a.isSelf(node) {
		return a.srv.SubscribeFeed(ctx, eventsFeed, from)
	}
	if a.Nodes == nil {
		return nil, errors.New("this Node reaches no other")
	}
	cl, err := a.Nodes.Client(ctx, node)
	if err != nil {
		return nil, err
	}
	return cl.SubscribeFeed(ctx, eventsFeed, from)
}

// eventBatch answers a batch of events of nodes, the earliest first and
// at most limit, and what came of it (writeJSON). Each Node is read at
// once, at most fanOutWidth at a time and each within fanOutWait; one
// that does not answer is named, its place kept.
func (a *App) eventBatch(ctx context.Context, w http.ResponseWriter, r *http.Request, t *apppb.Token, nodes []keywire.NodeID, at eventCursor) string {
	limit := defaultEventBatch
	if l, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && l > 0 {
		limit = min(l, maxEventBatch)
	}
	batches := make([]state.FeedBatch, len(nodes))
	errs := make([]error, len(nodes))
	slots := make(chan struct{}, fanOutWidth)
	var wg sync.WaitGroup
	for i, n := range nodes {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			ctx, cancel := context.WithTimeout(ctx, fanOutWait)
			defer cancel()
			batches[i], errs[i] = a.readEvents(ctx, n, at, limit)
		})
	}
	wg.Wait()
	if ctx.Err() != nil {
		return writeJSON(ctx, w, nil)
	}
	type held struct {
		node  int
		seq   uint64
		at    int64
		event tokenEvent
	}
	var all []held
	out := eventBatchJSON{Events: []json.RawMessage{}, Resets: []eventReset{}, Unreachable: []string{}}
	for i, n := range nodes {
		if errs[i] != nil {
			out.Unreachable = append(out.Unreachable, a.nodeLabel(n))
			continue
		}
		b := batches[i]
		if b.Reset || b.Missed > 0 {
			out.Reset = true
			out.Missed += b.Missed
			out.Resets = append(out.Resets, eventReset{Node: a.nodeURIOf(n), Missed: b.Missed})
		}
		for _, entry := range b.Entries {
			if e, ok := a.eventFor(t, n, entry); ok {
				all = append(all, held{node: i, seq: entry.Seq, at: int64(entry.TimeMs), event: e})
			}
		}
	}
	slices.SortStableFunc(all, func(x, y held) int { return cmp.Compare(x.at, y.at) })
	// A Node all of whose events go moves on to its batch's end, past
	// those its scope withheld; one cut off by the limit, to the last
	// that went.
	last := map[int]uint64{}
	if len(all) > limit {
		for _, h := range all[limit:] {
			if _, ok := last[h.node]; !ok {
				last[h.node] = 0
			}
		}
		all = all[:limit]
		for _, h := range all {
			if _, cut := last[h.node]; cut {
				last[h.node] = h.seq
			}
		}
	}
	next := at.clone()
	for i, n := range nodes {
		if errs[i] != nil {
			continue
		}
		c := batches[i].Cursor
		if seq, cut := last[i]; cut {
			if seq == 0 {
				// None of its events went: it stays where it was.
				continue
			}
			c.Seq = seq
		}
		next.set(n, c)
	}
	for _, h := range all {
		out.Events = append(out.Events, json.RawMessage(h.event.json))
	}
	out.Cursor = next.String()
	b, _ := json.Marshal(out)
	return writeJSON(ctx, w, b)
}

type eventBatchJSON struct {
	Events      []json.RawMessage `json:"events"`
	Cursor      string            `json:"cursor"`
	Reset       bool              `json:"reset"`
	Missed      uint64            `json:"missed"`
	Resets      []eventReset      `json:"resets"`
	Unreachable []string          `json:"unreachable"`
}

type eventReset struct {
	Node   string `json:"node"`
	Missed uint64 `json:"missed"`
}

// nodeBatch is a batch of one Node's feed, or that the Node dropped out.
type nodeBatch struct {
	node    keywire.NodeID
	batch   state.FeedBatch
	dropped bool
}

// followNode follows node's feed from from, by sub if it is not nil,
// until ctx ends, handing its batches to out; when the Node drops out it says so once, and follows
// it again from where it was, waiting longer each time up to eventRetry.
// out is the stream's one bounded channel: a Node hands it one batch at a
// time.
func (a *App) followNode(ctx context.Context, node keywire.NodeID, from *state.FeedCursor, sub *state.FeedSubscription, out chan<- nodeBatch) {
	wait := time.Second
	dropped := false
	for ctx.Err() == nil {
		var err error
		if sub == nil {
			sub, err = a.followEvents(ctx, node, from)
		}
		for err == nil {
			var b state.FeedBatch
			if b, err = sub.Next(ctx); err != nil {
				break
			}
			wait, dropped = time.Second, false
			select {
			case out <- nodeBatch{node: node, batch: b}:
				from = &b.Cursor
			case <-ctx.Done():
				_ = sub.Close()
				return
			}
		}
		if sub != nil {
			_ = sub.Close()
			sub = nil
		}
		if ctx.Err() != nil {
			return
		}
		if !dropped {
			dropped = true
			select {
			case out <- nodeBatch{node: node, dropped: true}:
			case <-ctx.Done():
				return
			}
		}
		select {
		case <-time.After(wait):
		case <-ctx.Done():
			return
		}
		wait = min(2*wait, eventRetry)
	}
}

// eventStream streams events of nodes to token t from at until the stream
// ends, and answers how it ended, as a call's record says it.
func (a *App) eventStream(ctx context.Context, w http.ResponseWriter, t *apppb.Token, nodes []keywire.NodeID, at eventCursor) string {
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
	follow, stop := context.WithCancel(ctx)
	// This Node's own feed must be there to follow; another's may join.
	var local *state.FeedSubscription
	if i := slices.IndexFunc(nodes, a.isSelf); i >= 0 {
		var err error
		if local, err = a.srv.SubscribeFeed(follow, eventsFeed, at.of(nodes[i])); err != nil {
			stop()
			status, code, msg := apiFailure(err)
			return apiError(ctx, w, status, code, msg)
		}
	}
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
		if local != nil {
			_ = local.Close()
		}
		stop()
		return ended()
	}
	batches := make(chan nodeBatch, len(nodes))
	var followers sync.WaitGroup
	defer func() { stop(); followers.Wait() }()
	for _, n := range nodes {
		var sub *state.FeedSubscription
		if a.isSelf(n) {
			sub = local
		}
		followers.Go(func() { a.followNode(follow, n, at.of(n), sub, batches) })
	}
	cursor := at.clone()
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
		case b := <-batches:
			if !send(func() error { return a.writeEvents(w, t, b, cursor) }) {
				return ended()
			}
		}
	}
}

// writeEvents writes b, a batch of one Node's feed or its dropping out,
// moving cursor on as it goes.
func (a *App) writeEvents(w http.ResponseWriter, t *apppb.Token, b nodeBatch, cursor eventCursor) error {
	node := a.nodeURIOf(b.node)
	if b.dropped {
		_, err := fmt.Fprintf(w, "event: unreachable\ndata: {\"node\":%q}\n\n", node)
		return err
	}
	if b.batch.Reset || b.batch.Missed > 0 {
		if _, err := fmt.Fprintf(w, "event: reset\ndata: {\"node\":%q,\"missed\":%d}\n\n", node, b.batch.Missed); err != nil {
			return err
		}
	}
	for _, entry := range b.batch.Entries {
		e, ok := a.eventFor(t, b.node, entry)
		if !ok {
			continue
		}
		// Each event's id is the place just past it, so a reader cut off
		// mid-batch resumes from there.
		cursor.set(b.node, state.FeedCursor{Epoch: b.batch.Cursor.Epoch, Seq: entry.Seq})
		if _, err := fmt.Fprintf(w, "id: %s\nevent: %s\ndata: %s\n\n", cursor, e.typ, e.json); err != nil {
			return err
		}
	}
	// Entries the scope withheld move the place on too.
	cursor.set(b.node, b.batch.Cursor)
	_, err := fmt.Fprintf(w, "id: %s\n\n", cursor)
	return err
}

// eventFor is entry of node's feed as JSON for token t, if t's scope
// reaches it: an event of a session in it, or, for a token of the Node or
// the Network, of its agents and the Node; never of its devices and
// pairings.
func (a *App) eventFor(t *apppb.Token, node keywire.NodeID, entry state.FeedEntry) (tokenEvent, bool) {
	e, err := eventOf(entry)
	if err != nil || !a.eventInScope(t.GetScope(), node, e) {
		return tokenEvent{}, false
	}
	e.Node = a.nodeURIOf(node)
	b, err := protojson.Marshal(e)
	if err != nil {
		return tokenEvent{}, false
	}
	return tokenEvent{typ: e.GetType(), json: string(b)}, true
}

type tokenEvent struct{ typ, json string }

// eventInScope says whether scope reaches e, of node's feed: an event of a
// session the scope reaches, by what the event says of it (as a read of
// that session is judged, scopeReaches), or, for a scope of the Node or
// the Network, of its agents and the Node; never of its devices and
// pairings.
func (a *App) eventInScope(scope *apppb.TokenScope, node keywire.NodeID, e *apppb.Event) bool {
	if strings.HasPrefix(e.GetType(), "device.") || strings.HasPrefix(e.GetType(), "pairing.") {
		return false
	}
	if n, ok := a.scopeNode(scope); ok && n != node {
		return false
	}
	switch k := scope.GetKind().(type) {
	case *apppb.TokenScope_Network, *apppb.TokenScope_Node:
		return true
	case *apppb.TokenScope_Session:
		return e.GetSession() != "" && validID(e.GetSession()) && k.Session == a.nodeURIOf(node)+"/sessions/"+e.GetSession()
	case *apppb.TokenScope_Project:
		dir := k.Project.GetDir()
		return e.GetCwd() != "" && (within(dir, e.GetCwd()) || within(dir, e.GetProject()))
	}
	return false
}
