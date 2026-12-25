package codex

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/openvandra/vandra/internal/app"
)

const (
	// maxCalls bounds normal requests awaiting a reply.
	maxCalls = 16
	// maxCleanupCalls reserves bounded slots exclusively for cleanup RPCs
	// (thread/unsubscribe) so saturated normal calls cannot block unloading an
	// abandoned handoff thread. Total in-flight calls never exceed
	// maxCalls + maxCleanupCalls.
	maxCleanupCalls = 4
	// maxThreadBacklog bounds a thread's undelivered messages; a turn that
	// falls this far behind is failed rather than fed out of order.
	maxThreadBacklog = 1024
	// maxActive bounds the threads tracked as running a turn.
	maxActive = 1024
	// maxParents bounds the subagents' threads tracked, and maxDepth how
	// far up a subagent's request is passed.
	maxParents = 1024
	maxDepth   = 8
	// writeTimeout bounds sending one message to app-server.
	writeTimeout = 10 * time.Second
)

// wire carries one JSON-RPC message per frame.
type wire interface {
	read(ctx context.Context) ([]byte, error)
	write(ctx context.Context, msg []byte) error
	close() error
}

// message is any JSON-RPC message from app-server. A request from the
// server has both ID and Method; a reply has only ID; a notification only
// Method.
type message struct {
	ID     json.RawMessage `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *rpcError       `json:"error,omitempty"`
	// gen is the monotonic turnSeq assigned by rpc.track for turn/started.
	gen uint64
}

type rpcError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *rpcError) Error() string { return fmt.Sprintf("codex: %s (%d)", e.Message, e.Code) }

// threadSub is one subscriber's delivery state for a thread.
type threadSub struct {
	ch             chan message
	rejectRequests bool
	rejected       bool
	sawTerminal    bool
	rejectedCh     chan struct{} // closed once under r.mu when rejected becomes true
}

// rpc is a JSON-RPC client of one app-server connection. Server messages
// naming a thread go to that thread's subscriber, in order.
type rpc struct {
	w    wire
	done chan struct{}
	err  error // set before done closes

	writeMu sync.Mutex

	mu           sync.Mutex
	next         int64
	calls        map[int64]chan message
	cleanupCalls map[int64]struct{}
	threads      map[string]*threadSub
	// providers holds the limits key of each subscribed live turn; empty is home.
	// Completion removes it in routing order, before the subscriber handles it.
	providers map[string]string
	// active holds the turn each thread is running, as app-server reports
	// it whoever subscribes; changed closes and is replaced on every change.
	// turnSeq / activeGen / genFloor track monotonic per-thread turn/started
	// generations, bounded by maxActive. activeOverflow latches true if
	// active ever hits maxActive and cannot track a new thread (fail-closed).
	active         map[string]string
	activeGen      map[string]uint64
	turnSeq        uint64
	genFloor       uint64
	activeOverflow bool
	changed        chan struct{}
	// watches are those looking for the turn a thread runs.
	watches map[*watch]struct{}
	// parents holds the thread that started each subagent's.
	parents map[string]string
	// rejectedShared tracks threads whose shared compaction subscription
	// refused a server request so follow-up requests racing with unsubscribe
	// receive the same protocol error rather than the unsubscribed fallback or
	// climbing to a parent turn. Bounded by maxActive; rejectedSharedOverflow
	// latches true on overflow (fail-closed, never evicting tracked threads).
	rejectedShared         map[string]struct{}
	rejectedSharedOverflow bool
	plan                   planRead
	unattributed           int
	unloggedAt             time.Time
}

var errClosed = fmt.Errorf("codex: connection to app-server closed: %w", app.ErrTransient)

func newRPC(w wire) *rpc {
	r := &rpc{w: w, done: make(chan struct{}), calls: map[int64]chan message{}, cleanupCalls: map[int64]struct{}{}, threads: map[string]*threadSub{}, providers: map[string]string{},
		active: map[string]string{}, activeGen: map[string]uint64{}, changed: make(chan struct{}), watches: map[*watch]struct{}{}, parents: map[string]string{}, rejectedShared: map[string]struct{}{}}
	go r.readLoop()
	return r
}

func (r *rpc) readLoop() {
	var err error
	for {
		var b []byte
		b, err = r.w.read(context.Background())
		if err != nil {
			break
		}
		var m message
		if json.Unmarshal(b, &m) != nil {
			continue
		}
		if m.Method == "" {
			r.reply(m)
			continue
		}
		r.route(m)
	}
	r.mu.Lock()
	r.err = fmt.Errorf("%w: %v", errClosed, err)
	r.plan.due = false
	r.mu.Unlock()
	close(r.done)
	_ = r.w.close()
}

func (r *rpc) reply(m message) {
	var id int64
	if json.Unmarshal(m.ID, &id) != nil {
		return
	}
	r.mu.Lock()
	ch := r.calls[id]
	delete(r.calls, id)
	delete(r.cleanupCalls, id)
	// Updates from here on are not in the limits read's answer.
	if ch != nil && id == r.plan.asked {
		r.plan.reading = false
	}
	r.mu.Unlock()
	if ch != nil {
		ch <- m
	}
}

// route hands a notification or server request to its thread's subscriber.
// Server requests for no subscriber are refused, so that consent is never
// left hanging or implied.
func (r *rpc) route(m message) {
	var p struct {
		ThreadID string `json:"threadId"`
		Turn     struct {
			ID string `json:"id"`
		} `json:"turn"`
		Status struct {
			Type string `json:"type"`
		} `json:"status"`
	}
	_ = json.Unmarshal(m.Params, &p)
	r.mu.Lock()
	if m.Method == "account/rateLimits/updated" && m.ID == nil {
		r.routeLimitsLocked(m)
		r.mu.Unlock()
		return
	}
	if m.Method == "skills/changed" && m.ID == nil {
		for thread := range r.threads {
			r.deliverLocked(thread, m)
		}
		r.mu.Unlock()
		return
	}
	completed := m.Method == "turn/completed" && p.Turn.ID != "" &&
		(r.active[p.ThreadID] == "" || r.active[p.ThreadID] == p.Turn.ID)
	rests, _ := resting(p.Status.Type)
	inactiveStatus := m.Method == "thread/status/changed" && rests
	started := m.Method == "turn/started" && p.Turn.ID != ""
	r.track(p.ThreadID, &m)
	r.adopt(m)
	if p.ThreadID != "" {
		if sub := r.threads[p.ThreadID]; sub != nil {
			if started {
				sub.sawTerminal = false
			} else if completed || inactiveStatus {
				sub.sawTerminal = true
			}
		}
	}
	walkParents := m.ID != nil || m.Method == "serverRequest/resolved" ||
		m.Method == "item/completed" && bytes.Contains(m.Params, []byte(`"dynamicToolCall"`))
	var delivered, rejected bool
	var seen [maxDepth + 1]string
	cur := p.ThreadID
	for depth := 0; ; depth++ {
		if cur != "" {
			if r.threads[cur] != nil {
				delivered, rejected = r.routeToSubscriberLocked(cur, m)
				if delivered || rejected {
					break
				}
			}
			if _, ok := r.rejectedShared[cur]; ok {
				if m.ID != nil {
					rejected = true
				}
				break
			}
			if m.ID != nil && r.rejectedSharedOverflow {
				rejected = true
				break
			}
		} else if m.ID != nil && r.rejectedSharedOverflow {
			rejected = true
			break
		}
		if !walkParents || cur == "" || depth == maxDepth {
			break
		}
		seen[depth] = cur
		next := r.parents[cur]
		if next == "" {
			break
		}
		cycled := false
		for i := range depth + 1 {
			if seen[i] == next {
				cycled = true
				break
			}
		}
		if cycled {
			break
		}
		cur = next
	}
	if completed {
		delete(r.providers, p.ThreadID)
	}
	if (completed || inactiveStatus) && r.threads[p.ThreadID] == nil && r.active[p.ThreadID] == "" && !r.activeOverflow {
		delete(r.rejectedShared, p.ThreadID)
	}
	r.mu.Unlock()
	if rejected {
		_ = r.respondError(m.ID, "unexpected request during shared compaction")
	} else if !delivered && m.ID != nil {
		if m.Method == "item/tool/call" {
			_ = r.respond(m.ID, toolReply("Error: no client is handling this thread", false))
		} else {
			_ = r.respondError(m.ID, "no client is handling this thread")
		}
	}
}

// adopt notes, from a call starting or steering subagents, whose they
// are. Called with r.mu held.
func (r *rpc) adopt(m message) {
	if m.Method != "item/started" && m.Method != "item/completed" || !bytes.Contains(m.Params, []byte(`"collabAgentToolCall"`)) {
		return
	}
	var p struct {
		Item struct {
			Type      string   `json:"type"`
			Sender    string   `json:"senderThreadId"`
			Receivers []string `json:"receiverThreadIds"`
		} `json:"item"`
	}
	if json.Unmarshal(m.Params, &p) != nil || p.Item.Type != "collabAgentToolCall" || p.Item.Sender == "" {
		return
	}
	for _, child := range p.Item.Receivers {
		if child == p.Item.Sender {
			continue
		}
		if _, ok := r.parents[child]; !ok && len(r.parents) >= maxParents {
			return
		}
		r.parents[child] = p.Item.Sender
	}
}

// routeToSubscriberLocked delivers m to thread's subscriber unless it is a
// server request targeting a shared-compaction subscriber that refuses all
// server requests at routing time. Called with r.mu held.
func (r *rpc) routeToSubscriberLocked(thread string, m message) (delivered, rejected bool) {
	sub := r.threads[thread]
	if sub == nil {
		return false, false
	}
	if m.ID != nil && sub.rejectRequests {
		if !sub.rejected {
			sub.rejected = true
			if sub.rejectedCh != nil {
				close(sub.rejectedCh)
			}
		}
		r.markRejectedSharedLocked(thread)
		return false, true
	}
	return r.deliverLocked(thread, m), false
}

func (r *rpc) markRejectedSharedLocked(thread string) {
	if thread == "" {
		return
	}
	if r.rejectedShared == nil {
		r.rejectedShared = map[string]struct{}{}
	}
	if _, ok := r.rejectedShared[thread]; ok {
		return
	}
	if len(r.rejectedShared) >= maxActive {
		r.rejectedSharedOverflow = true
		return
	}
	r.rejectedShared[thread] = struct{}{}
}

// deliverLocked queues m, ending a subscriber's stream if it fell behind.
// Called with r.mu held.
func (r *rpc) deliverLocked(thread string, m message) bool {
	sub := r.threads[thread]
	if sub != nil && len(sub.ch) == cap(sub.ch) {
		// The subscriber fell behind; end its stream.
		delete(r.threads, thread)
		delete(r.providers, thread)
		if sub.rejected && sub.sawTerminal && r.active[thread] == "" && !r.activeOverflow {
			delete(r.rejectedShared, thread)
		}
		close(sub.ch)
		sub = nil
	}
	if sub != nil {
		sub.ch <- m
	}
	return sub != nil
}

// track follows which turn thread is running. Called with r.mu held.
func (r *rpc) track(thread string, m *message) {
	var p struct {
		Turn struct {
			ID string `json:"id"`
		} `json:"turn"`
		Status struct {
			Type string `json:"type"`
		} `json:"status"`
	}
	switch m.Method {
	case "turn/started", "turn/completed", "thread/status/changed":
	default:
		return
	}
	_ = json.Unmarshal(m.Params, &p)
	rests, _ := resting(p.Status.Type)
	r.outdateLocked(thread)
	for w := range r.watches {
		if w.thread != thread {
			continue
		}
		switch {
		case m.Method == "turn/completed":
			w.ended = p.Turn.ID
		case m.Method == "turn/started", !rests && p.Status.Type != statusErrored:
			w.ended = ""
		}
	}
	switch {
	case m.Method == "turn/started" && p.Turn.ID != "":
		r.turnSeq++
		if _, ok := r.activeGen[thread]; !ok && len(r.activeGen) >= maxActive {
			r.activeGen = map[string]uint64{}
			r.genFloor = r.turnSeq
		}
		r.activeGen[thread] = r.turnSeq
		m.gen = r.turnSeq
		r.setActiveLocked(thread, p.Turn.ID)
	case m.Method == "turn/completed" && r.active[thread] == p.Turn.ID,
		m.Method == "thread/status/changed" && rests:
		r.clearActiveLocked(thread, r.active[thread])
	}
}

// activeTurn returns the turn thread is running, if any, and a channel
// that closes when that may have changed.
func (r *rpc) activeTurn(thread string) (string, <-chan struct{}) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.active[thread], r.changed
}

// activeState returns thread's currently tracked active turn id, its
// monotonic turn/started generation, and whether active tracking on this
// connection has not overflowed maxActive.
func (r *rpc) activeState(thread string) (string, uint64, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.activeOverflow {
		return "", 0, false
	}
	return r.active[thread], r.activeGenLocked(thread), true
}

func (r *rpc) activeGenLocked(thread string) uint64 {
	if g, ok := r.activeGen[thread]; ok {
		return g
	}
	return r.genFloor
}

func (r *rpc) setActive(thread, turn string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.setActiveLocked(thread, turn)
}

// clearActive forgets that thread runs turn, unless it has moved on.
func (r *rpc) clearActive(thread, turn string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.outdateLocked(thread)
	r.clearActiveLocked(thread, turn)
}

// watch notes what is told of thread's turns while the one it runs is
// looked for: outdated, that it may have changed since the turns were last
// asked for, and ended, the one that ended last, with the thread not said
// to be running any since. What the thread runs is active's alone to say.
type watch struct {
	thread   string
	outdated bool
	ended    string
}

func (r *rpc) watch(thread string) *watch {
	w := &watch{thread: thread}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.watches[w] = struct{}{}
	return w
}

func (r *rpc) unwatch(w *watch) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.watches, w)
}

// current has w go by the turns asked for from now on.
func (r *rpc) current(w *watch) {
	r.mu.Lock()
	defer r.mu.Unlock()
	w.outdated = false
}

// sawEnd says whether w's thread, listing last as its latest turn, was told
// to have ended the turn it ran: that of another than last says nothing of
// last.
func (r *rpc) sawEnd(w *watch, last *listedTurn) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return w.ended != "" && r.active[w.thread] == "" &&
		(last.ID == w.ended || last.ID != "" && last.over())
}

// agrees says whether last, listed as the latest turn of w's thread, stands
// beside what was told of the thread. A turn that ended while it was listed
// may be listed as interrupted, or not at all, or with the one before it as
// the latest, so a list outdated since it was asked for does not stand.
func (r *rpc) agrees(w *watch, last *listedTurn) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if turn := r.active[w.thread]; turn != "" {
		return last.ID == turn && (last.Status == "inProgress" || last.over())
	}
	return !w.outdated
}

func (r *rpc) outdateLocked(thread string) {
	for w := range r.watches {
		if w.thread == thread {
			w.outdated = true
		}
	}
}

// setListed records turn, listed as running for w's thread, where nothing
// newer was said of it, and says whether turn is the one recorded. A list
// may be older than what notifications told, so another turn recorded stays,
// unless it is replaced: whoever names it there must not take the thread to
// be at rest until app-server says so.
func (r *rpc) setListed(w *watch, turn, replaced string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.setListedLocked(w, turn, replaced)
}

func (r *rpc) setListedLocked(w *watch, turn, replaced string) bool {
	if r.activeOverflow || turn == "" {
		return false
	}
	cur := r.active[w.thread]
	if cur == turn {
		return true
	}
	if cur != "" && cur != replaced || w.outdated || turn == w.ended {
		return false
	}
	return r.setActiveLocked(w.thread, turn)
}

// setLatest records last, listed for w's thread at systemError, unless it
// is over, and says whether what is recorded of the thread stands beside it.
func (r *rpc) setLatest(w *watch, last *listedTurn) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	cur := r.active[w.thread]
	if cur == "" && last.ID != "" && last.ID == w.ended {
		// Told to have ended, however it is listed.
		return true
	}
	if !last.over() {
		return r.setListedLocked(w, last.ID, "")
	}
	if w.outdated || cur != "" && cur != last.ID {
		return false
	}
	r.clearActiveLocked(w.thread, cur)
	return true
}

func (r *rpc) setActiveLocked(thread, turn string) bool {
	if _, ok := r.active[thread]; !ok && len(r.active) >= maxActive {
		r.activeOverflow = true
		r.signal()
		return false
	}
	r.active[thread] = turn
	r.signal()
	return true
}

func (r *rpc) clearActiveLocked(thread, turn string) {
	if cur, ok := r.active[thread]; ok && cur == turn {
		delete(r.active, thread)
		r.signal()
	}
}

func (r *rpc) signal() {
	close(r.changed)
	r.changed = make(chan struct{})
}

// subscribe returns thread's messages until unsubscribe; the channel closes
// early if the subscriber falls behind or the connection ends. Provider is
// the Vandra provider id, or empty for Codex's own sign-in.
func (r *rpc) subscribe(thread, provider string) (<-chan message, func()) {
	sub := &threadSub{ch: make(chan message, maxThreadBacklog)}
	r.mu.Lock()
	delete(r.rejectedShared, thread)
	r.threads[thread] = sub
	r.providers[thread] = provider
	r.mu.Unlock()
	return sub.ch, func() {
		r.mu.Lock()
		if r.threads[thread] == sub {
			delete(r.threads, thread)
			delete(r.providers, thread)
			close(sub.ch)
		}
		r.mu.Unlock()
	}
}

// subscribeIfIdle subscribes to thread's messages only if thread has no active
// turn, active tracking has not overflowed, and its turn/started generation
// still equals wantGen, checked atomically under r.mu. When rejectRequests is
// true, route never queues server requests (m.ID != nil) to the subscriber:
// each is answered with a protocol error outside r.mu and marks the
// subscription rejected.
func (r *rpc) subscribeIfIdle(thread, provider string, wantGen uint64, rejectRequests bool) (*threadSub, func(), bool) {
	sub := &threadSub{
		ch:             make(chan message, maxThreadBacklog),
		rejectRequests: rejectRequests,
	}
	if rejectRequests {
		sub.rejectedCh = make(chan struct{})
	}
	r.mu.Lock()
	if r.activeOverflow || r.active[thread] != "" || r.activeGenLocked(thread) != wantGen {
		r.mu.Unlock()
		return nil, nil, false
	}
	delete(r.rejectedShared, thread)
	r.threads[thread] = sub
	r.providers[thread] = provider
	r.mu.Unlock()
	return sub, func() {
		r.mu.Lock()
		if r.threads[thread] == sub {
			delete(r.threads, thread)
			delete(r.providers, thread)
			if sub.rejected && sub.sawTerminal && r.active[thread] == "" && !r.activeOverflow {
				delete(r.rejectedShared, thread)
			}
			close(sub.ch)
		}
		r.mu.Unlock()
	}, true
}

func (r *rpc) subRejected(sub *threadSub) bool {
	if sub == nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return sub.rejected
}

// unsentError marks an error returned before any byte of a request was passed
// to the wire, proving app-server never received the request.
type unsentError struct {
	err error
}

func (e unsentError) Error() string { return e.err.Error() }
func (e unsentError) Unwrap() error { return e.err }

func isUnsent(err error) bool {
	var u unsentError
	return errors.As(err, &u)
}

// errBusyBeforeSend wraps errBusy when callIfIdle refused to send a request
// after acquiring writeMu and before writing any bytes to the wire.
var errBusyBeforeSend = fmt.Errorf("%w: another client may have it open", errBusy)

// call sends a request and decodes its result into out.
func (r *rpc) call(ctx context.Context, method string, params, out any) error {
	return r.callChecked(ctx, method, params, out, nil, nil, false)
}

// callCleanup sends a bounded cleanup request (thread/unsubscribe) using the
// reserved maxCleanupCalls pool so saturated normal calls cannot block cleanup.
func (r *rpc) callCleanup(ctx context.Context, method string, params, out any) error {
	return r.callChecked(ctx, method, params, out, nil, nil, true)
}

// callIfIdle sends a request only if thread is still idle at generation
// wantGen (and active tracking has not overflowed and sub has not rejected a
// conflicting server request) after marshaling and acquiring writeMu,
// immediately before writing to the wire. If the check fails, zero bytes are
// written and errBusyBeforeSend is returned. If sub carries a rejectedCh
// (shared non-Vandra compaction), waiting for the reply also aborts with
// non-unsent errBusy as soon as rejectedCh closes.
func (r *rpc) callIfIdle(ctx context.Context, thread string, wantGen uint64, sub *threadSub, method string, params, out any) error {
	var abortCh <-chan struct{}
	if sub != nil {
		abortCh = sub.rejectedCh
	}
	return r.callChecked(ctx, method, params, out, func() error {
		r.mu.Lock()
		idle := !r.activeOverflow && r.active[thread] == "" && r.activeGenLocked(thread) == wantGen
		if idle && sub != nil && sub.rejected {
			idle = false
		}
		r.mu.Unlock()
		if !idle {
			return errBusyBeforeSend
		}
		return nil
	}, abortCh, false)
}

func (r *rpc) callChecked(ctx context.Context, method string, params, out any, preWrite func() error, abortCh <-chan struct{}, cleanup bool) error {
	r.mu.Lock()
	if cleanup {
		if len(r.cleanupCalls) >= maxCleanupCalls || len(r.calls) >= maxCalls+maxCleanupCalls {
			r.mu.Unlock()
			return unsentError{errors.New("codex: too many cleanup requests in flight")}
		}
	} else {
		if len(r.calls)-len(r.cleanupCalls) >= maxCalls || len(r.calls) >= maxCalls+maxCleanupCalls {
			r.mu.Unlock()
			return unsentError{errors.New("codex: too many requests in flight")}
		}
	}
	r.next++
	id := r.next
	if method == planReadMethod {
		r.plan.asked = id
	}
	ch := make(chan message, 1)
	r.calls[id] = ch
	if cleanup {
		if r.cleanupCalls == nil {
			r.cleanupCalls = map[int64]struct{}{}
		}
		r.cleanupCalls[id] = struct{}{}
	}
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		delete(r.calls, id)
		delete(r.cleanupCalls, id)
		r.mu.Unlock()
	}()
	if err := r.sendChecked(ctx, map[string]any{"id": id, "method": method, "params": params}, preWrite); err != nil {
		return err
	}
	aborted := func() bool {
		if abortCh == nil {
			return false
		}
		select {
		case <-abortCh:
			return true
		default:
			return false
		}
	}
	if aborted() {
		return fmt.Errorf("%w: another client may have it open", errBusy)
	}
	select {
	case <-abortCh:
		return fmt.Errorf("%w: another client may have it open", errBusy)
	case m := <-ch:
		if aborted() {
			return fmt.Errorf("%w: another client may have it open", errBusy)
		}
		// Acknowledged operations such as turn/steer must not be retried
		// just because the turn ended after the reply won.
		if m.Error != nil {
			return m.Error
		}
		if out == nil {
			return nil
		}
		return json.Unmarshal(m.Result, out)
	case <-r.done:
		if aborted() {
			return fmt.Errorf("%w: another client may have it open", errBusy)
		}
		return r.closedErr()
	case <-ctx.Done():
		if aborted() {
			return fmt.Errorf("%w: another client may have it open", errBusy)
		}
		return ctx.Err()
	}
}

func (r *rpc) notify(ctx context.Context, method string, params any) error {
	return r.send(ctx, map[string]any{"method": method, "params": params})
}

func (r *rpc) respond(id json.RawMessage, result any) error {
	return r.send(context.Background(), map[string]any{"id": id, "result": result})
}

func (r *rpc) respondError(id json.RawMessage, msg string) error {
	return r.send(context.Background(), map[string]any{"id": id, "error": map[string]any{"code": -32603, "message": msg}})
}

// send writes one message, giving up after writeTimeout: a connection
// that cannot take a message that long is wedged.
func (r *rpc) send(ctx context.Context, v any) error {
	return r.sendChecked(ctx, v, nil)
}

// sendChecked marshals v, acquires writeMu, runs preWrite if non-nil (enforcing
// lock order writeMu -> mu without deadlocking readLoop), and writes to wire.
// Any error returned before entering r.w.write is wrapped in unsentError so
// callers know zero bytes reached the wire; errors from r.w.write itself remain
// unwrapped because delivery is uncertain.
func (r *rpc) sendChecked(ctx context.Context, v any, preWrite func() error) error {
	b, err := json.Marshal(v)
	if err != nil {
		return unsentError{err}
	}
	r.writeMu.Lock()
	defer r.writeMu.Unlock()
	if err := ctx.Err(); err != nil {
		return unsentError{err}
	}
	select {
	case <-r.done:
		return unsentError{r.closedErr()}
	default:
	}
	if preWrite != nil {
		if err := preWrite(); err != nil {
			return unsentError{err}
		}
	}
	write, cancel := context.WithTimeout(context.WithoutCancel(ctx), writeTimeout)
	defer cancel()
	return r.w.write(write, b)
}

func (r *rpc) closedErr() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.err
}

func (r *rpc) alive() bool {
	select {
	case <-r.done:
		return false
	default:
		return true
	}
}

func (r *rpc) close() {
	_ = r.w.close()
	<-r.done
}
