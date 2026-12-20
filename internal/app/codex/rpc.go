package codex

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/Bowl42/vandra/internal/app"
)

const (
	// maxCalls bounds requests awaiting a reply.
	maxCalls = 16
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
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *rpcError) Error() string { return fmt.Sprintf("codex: %s (%d)", e.Message, e.Code) }

// rpc is a JSON-RPC client of one app-server connection. Server messages
// naming a thread go to that thread's subscriber, in order.
type rpc struct {
	w    wire
	done chan struct{}
	err  error // set before done closes

	writeMu sync.Mutex

	mu      sync.Mutex
	next    int64
	calls   map[int64]chan message
	threads map[string]chan message
	// providers holds the limits key of each subscribed live turn; empty is home.
	// Completion removes it in routing order, before the subscriber handles it.
	providers map[string]string
	// active holds the turn each thread is running, as app-server reports
	// it whoever subscribes; changed closes and is replaced on every change.
	active  map[string]string
	changed chan struct{}
	// parents holds the thread that started each subagent's.
	parents      map[string]string
	plan         planRead
	unattributed int
	unloggedAt   time.Time
}

var errClosed = fmt.Errorf("codex: connection to app-server closed: %w", app.ErrTransient)

func newRPC(w wire) *rpc {
	r := &rpc{w: w, done: make(chan struct{}), calls: map[int64]chan message{}, threads: map[string]chan message{}, providers: map[string]string{},
		active: map[string]string{}, changed: make(chan struct{}), parents: map[string]string{}}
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
	r.track(p.ThreadID, m)
	r.adopt(m)
	delivered := r.deliverLocked(p.ThreadID, m)
	if !delivered && (m.ID != nil || m.Method == "serverRequest/resolved" ||
		m.Method == "item/completed" && bytes.Contains(m.Params, []byte(`"dynamicToolCall"`))) {
		// No one follows a subagent's thread: what it asks goes to whoever
		// follows the thread that started it.
		thread := p.ThreadID
		for range maxDepth {
			if thread = r.parents[thread]; thread == "" || r.threads[thread] != nil {
				break
			}
		}
		if thread != "" {
			delivered = r.deliverLocked(thread, m)
		}
	}
	if completed {
		delete(r.providers, p.ThreadID)
	}
	r.mu.Unlock()
	if !delivered && m.ID != nil {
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

// deliverLocked queues m, ending a subscriber's stream if it fell behind.
// Called with r.mu held.
func (r *rpc) deliverLocked(thread string, m message) bool {
	ch := r.threads[thread]
	if ch != nil && len(ch) == cap(ch) {
		// The subscriber fell behind; end its stream.
		delete(r.threads, thread)
		delete(r.providers, thread)
		close(ch)
		ch = nil
	}
	if ch != nil {
		ch <- m
	}
	return ch != nil
}

// track follows which turn thread is running. Called with r.mu held.
func (r *rpc) track(thread string, m message) {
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
	switch {
	case m.Method == "turn/started" && p.Turn.ID != "":
		r.setActiveLocked(thread, p.Turn.ID)
	case m.Method == "turn/completed" && r.active[thread] == p.Turn.ID,
		m.Method == "thread/status/changed" && p.Status.Type != "active":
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

func (r *rpc) setActive(thread, turn string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.setActiveLocked(thread, turn)
}

// clearActive forgets that thread runs turn, unless it has moved on.
func (r *rpc) clearActive(thread, turn string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.clearActiveLocked(thread, turn)
}

func (r *rpc) setActiveLocked(thread, turn string) {
	if _, ok := r.active[thread]; !ok && len(r.active) >= maxActive {
		return
	}
	r.active[thread] = turn
	r.signal()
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
	ch := make(chan message, maxThreadBacklog)
	r.mu.Lock()
	r.threads[thread] = ch
	r.providers[thread] = provider
	r.mu.Unlock()
	return ch, func() {
		r.mu.Lock()
		if r.threads[thread] == ch {
			delete(r.threads, thread)
			delete(r.providers, thread)
			close(ch)
		}
		r.mu.Unlock()
	}
}

// call sends a request and decodes its result into out.
func (r *rpc) call(ctx context.Context, method string, params, out any) error {
	r.mu.Lock()
	if len(r.calls) >= maxCalls {
		r.mu.Unlock()
		return errors.New("codex: too many requests in flight")
	}
	r.next++
	id := r.next
	if method == planReadMethod {
		r.plan.asked = id
	}
	ch := make(chan message, 1)
	r.calls[id] = ch
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		delete(r.calls, id)
		r.mu.Unlock()
	}()
	if err := r.send(ctx, map[string]any{"id": id, "method": method, "params": params}); err != nil {
		return err
	}
	select {
	case m := <-ch:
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
		return r.closedErr()
	case <-ctx.Done():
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
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	r.writeMu.Lock()
	defer r.writeMu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case <-r.done:
		return r.closedErr()
	default:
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
