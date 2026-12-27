// Package acp is a client of the Agent Client Protocol: JSON-RPC 2.0 over
// an agent's standard input and output, one message a line. Conn speaks it
// on any reader and writer; Start runs an agent's program to speak it with.
package acp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// MaxMessage bounds a message either side sends.
	MaxMessage = 16 << 20
	// maxCalls bounds the calls this side has open at once.
	maxCalls = 64
	// maxServing bounds the agent's requests answered at once; more are
	// refused.
	maxServing = 16
	// queued bounds the messages read and not yet handled; reading waits
	// while it is full.
	queued = 256
	// cancelGrace is how long a cancelled prompt waits for the agent to
	// end its turn before giving up on it.
	cancelGrace = 5 * time.Second
	// writeGrace is how long a write may still take once its ctx has ended.
	writeGrace = time.Second

	codeMethodNotFound = -32601
	codeInvalidParams  = -32602
	codeInternal       = -32603
	codeBusy           = -32000
)

var (
	// ErrClosed is the connection ended.
	ErrClosed = errors.New("acp: connection closed")
	// ErrTooLarge is a message longer than MaxMessage.
	ErrTooLarge = errors.New("acp: message too large")
	// ErrMalformed is a line that is not a JSON-RPC message.
	ErrMalformed = errors.New("acp: malformed message")
)

// Handler is told what the agent sends unasked. Update is called for each
// session/update in the order they come, and before the answer to any call
// that follows them; it should not block for long. RequestPermission may
// be called concurrently; its ctx ends when the request is cancelled, by
// the agent, by Cancel or by the connection closing.
type Handler interface {
	Update(n SessionNotification)
	RequestPermission(ctx context.Context, r RequestPermissionRequest) (Outcome, error)
}

// RPCError is an error the agent answered a call with.
type RPCError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *RPCError) Error() string { return fmt.Sprintf("acp: %s (%d)", e.Message, e.Code) }

type message struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
	raw     []byte
}

// waiting is a call waiting for its answer, and what to do as it comes,
// before the messages after it are handled.
type waiting struct {
	ch       chan answer
	answered func()
}

type answer struct {
	result json.RawMessage
	err    error
}

// serving is a request of the agent's being answered.
type serving struct {
	session string
	cancel  context.CancelCauseFunc
}

// ConnOptions configures a Conn started on a new or reattached agent stream.
type ConnOptions struct {
	// NextID is the highest JSON-RPC request ID already sent on this stream;
	// new calls start above it.
	NextID int64
	// Answered holds raw JSON-RPC request IDs already answered by an earlier
	// process; replayed permission requests with these IDs are skipped.
	Answered map[string]bool
	// DetachErr, if non-nil, is the context cause meaning the client is
	// detaching: Prompt returns without cancelling the turn and in-flight
	// permission handlers exit without sending a reply.
	DetachErr error
	// OnPin and OnUnpin keep pending permission request lines pinned in a
	// holder against output log wrap.
	OnPin   func(key string, line []byte)
	OnUnpin func(key string)
	// Prompts are in-flight session/prompt calls started before reattach,
	// registered before reading begins so replayed or live responses match.
	Prompts []*AdoptedPrompt
}

// AdoptedPrompt waits for an in-flight session/prompt started by an earlier
// process on the same held agent.
type AdoptedPrompt struct {
	SessionID string
	ID        int64
	ch        chan answer
	c         *Conn
	end       func()
	once      sync.Once
}

// NewAdoptedPrompt prepares a waiter for sessionID's in-flight prompt id.
func NewAdoptedPrompt(sessionID string, id int64) *AdoptedPrompt {
	return &AdoptedPrompt{SessionID: sessionID, ID: id, ch: make(chan answer, 1)}
}

func (p *AdoptedPrompt) finish() {
	p.once.Do(func() {
		if p.end != nil {
			p.end()
		}
	})
}

// Forget drops the pending waiter without cancelling the turn on the agent.
func (p *AdoptedPrompt) Forget() {
	if p.c != nil {
		p.c.mu.Lock()
		delete(p.c.pending, p.ID)
		p.c.mu.Unlock()
	}
	p.finish()
}

// Wait blocks until the adopted prompt finishes or ctx ends. When ctx ends
// with ConnOptions.DetachErr it returns that cause without cancelling; any
// other cancellation sends session/cancel and waits briefly for the agent.
func (p *AdoptedPrompt) Wait(ctx context.Context) (PromptResponse, error) {
	defer p.finish()
	var out PromptResponse
	select {
	case a := <-p.ch:
		return out, a.decode("session/prompt", &out)
	case <-ctx.Done():
	}
	defer func() {
		p.c.mu.Lock()
		delete(p.c.pending, p.ID)
		p.c.mu.Unlock()
	}()
	if p.c.isDetach(ctx) {
		return PromptResponse{}, context.Cause(ctx)
	}
	if err := p.c.Cancel(p.SessionID); err != nil {
		return PromptResponse{}, ctx.Err()
	}
	select {
	case a := <-p.ch:
		if a.decode("session/prompt", &out) != nil {
			out = PromptResponse{}
		}
		return out, ctx.Err()
	case <-time.After(cancelGrace):
		return PromptResponse{}, ctx.Err()
	}
}

// turn is a prompt of the session's running, and whether it was
// cancelled: a permission request of it that comes after is cancelled.
type turn struct {
	cancelled bool
}

// Conn is a connection to an agent.
type Conn struct {
	h         Handler
	answered  map[string]bool
	detachErr error
	onPin     func(string, []byte)
	onUnpin   func(string)

	// wsem is held by the message being written.
	wsem chan struct{}
	w    io.Writer

	calls chan struct{}
	serve chan struct{}
	queue chan message
	done  chan struct{}

	mu      sync.Mutex
	next    int64
	pending map[int64]waiting
	serving map[string]serving
	turns   map[string]*turn
	err     error
	// ended is why reading ended, the connection ending with it once what
	// was read before is handled.
	ended error
}

// NewConn speaks to the agent writing to w and reading r, until r ends or
// Close. Run must be called to read.
func NewConn(r io.Reader, w io.Writer, h Handler) *Conn {
	return NewConnWith(r, w, h, ConnOptions{})
}

// NewConnWith speaks to the agent like NewConn, applying opts before reading.
func NewConnWith(r io.Reader, w io.Writer, h Handler, opts ConnOptions) *Conn {
	c := &Conn{
		h:         h,
		answered:  opts.Answered,
		detachErr: opts.DetachErr,
		onPin:     opts.OnPin,
		onUnpin:   opts.OnUnpin,
		w:         w,
		wsem:      make(chan struct{}, 1),
		calls:     make(chan struct{}, maxCalls),
		serve:     make(chan struct{}, maxServing),
		queue:     make(chan message, queued),
		done:      make(chan struct{}),
		next:      opts.NextID,
		pending:   map[int64]waiting{},
		serving:   map[string]serving{},
		turns:     map[string]*turn{},
	}
	for _, p := range opts.Prompts {
		p.c = c
		p.end = c.begin(p.SessionID)
		c.pending[p.ID] = waiting{ch: p.ch}
		if p.ID > c.next {
			c.next = p.ID
		}
	}
	go c.read(r)
	go c.dispatch()
	return c
}

// NextID is the highest JSON-RPC request ID allocated on c so far.
func (c *Conn) NextID() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.next
}

// Done is closed once the connection has ended; Err then says why.
func (c *Conn) Done() <-chan struct{} { return c.done }

func (c *Conn) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

// Close ends the connection: open calls fail with err, or ErrClosed,
// requests being answered are cancelled, and the writer is closed, if it
// closes, so that a write the agent does not read ends.
func (c *Conn) Close(err error) {
	c.closeWith(err, true)
}

// Detach ends the local connection without closing the writer or replying
// cancelled to open permission requests, leaving the agent running.
func (c *Conn) Detach(err error) {
	if err == nil && c.detachErr != nil {
		err = c.detachErr
	}
	c.closeWith(err, false)
}

func (c *Conn) closeWith(err error, closeWriter bool) {
	if err == nil {
		err = ErrClosed
	}
	c.mu.Lock()
	if c.err != nil {
		c.mu.Unlock()
		return
	}
	c.err = err
	pending, open := c.pending, c.serving
	c.pending, c.serving = map[int64]waiting{}, map[string]serving{}
	close(c.done)
	c.mu.Unlock()
	for _, w := range pending {
		w.ch <- answer{err: err}
	}
	for _, s := range open {
		s.cancel(err)
	}
	if closeWriter {
		if wc, ok := c.w.(io.Closer); ok {
			_ = wc.Close()
		}
	}
}

func (c *Conn) isDetach(ctx context.Context) bool {
	return c.detachErr != nil && errors.Is(context.Cause(ctx), c.detachErr)
}

func (c *Conn) isDetachErr(err error) bool {
	return c.detachErr != nil && errors.Is(err, c.detachErr)
}

func (c *Conn) pin(key string, line []byte) {
	if c.onPin != nil && len(line) > 0 {
		c.onPin(key, line)
	}
}

func (c *Conn) unpin(key string) {
	if c.onUnpin != nil {
		c.onUnpin(key)
	}
}

// read queues the messages read, in order. Once reading ends, the queue
// is closed: what was read before is handled before the connection ends.
func (c *Conn) read(r io.Reader) {
	br := bufio.NewReaderSize(r, 64<<10)
	end := func(err error) {
		c.mu.Lock()
		c.ended = err
		c.mu.Unlock()
		close(c.queue)
	}
	for {
		line, err := readLine(br)
		if err != nil {
			if errors.Is(err, io.EOF) {
				err = ErrClosed
			}
			end(err)
			return
		}
		line = bytes.TrimSpace(line)
		if len(line) == 0 {
			continue
		}
		var m message
		if json.Unmarshal(line, &m) != nil || m.JSONRPC != "2.0" || (m.Method == "" && len(m.ID) == 0) {
			end(fmt.Errorf("%w: %.80q", ErrMalformed, line))
			return
		}
		m.raw = line
		select {
		case c.queue <- m:
		case <-c.done:
			return
		}
	}
}

// readLine reads a line of at most MaxMessage bytes.
func readLine(br *bufio.Reader) ([]byte, error) {
	var line []byte
	for {
		part, err := br.ReadSlice('\n')
		if len(line)+len(part) > MaxMessage {
			return nil, ErrTooLarge
		}
		line = append(line, part...)
		switch {
		case err == nil:
			return line, nil
		case errors.Is(err, bufio.ErrBufferFull):
			continue
		case errors.Is(err, io.EOF) && len(bytes.TrimSpace(line)) > 0:
			return nil, fmt.Errorf("%w: unfinished last line", ErrMalformed)
		default:
			return nil, err
		}
	}
}

// dispatch handles messages in the order they were read, and ends the
// connection once they all are and reading has ended.
func (c *Conn) dispatch() {
	for {
		select {
		case m, ok := <-c.queue:
			if !ok {
				c.mu.Lock()
				err := c.ended
				c.mu.Unlock()
				c.Close(err)
				return
			}
			c.handle(m)
		case <-c.done:
			return
		}
	}
}

func (c *Conn) handle(m message) {
	switch {
	case m.Method == "" && len(m.ID) > 0:
		id, err := strconv.ParseInt(string(m.ID), 10, 64)
		if err != nil {
			return
		}
		c.mu.Lock()
		w, ok := c.pending[id]
		delete(c.pending, id)
		c.mu.Unlock()
		if !ok {
			return
		}
		if w.answered != nil && m.Error == nil {
			w.answered()
		}
		if m.Error != nil {
			w.ch <- answer{err: m.Error}
		} else {
			w.ch <- answer{result: m.Result}
		}
	case len(m.ID) == 0:
		c.notified(m)
	default:
		select {
		case c.serve <- struct{}{}:
			// Taken in before what follows it, so that a cancel coming
			// after it finds it.
			q := c.admit(m)
			go func() {
				defer func() { <-c.serve }()
				c.answer(m, q)
			}()
		default:
			c.reply(m.ID, nil, &RPCError{Code: codeBusy, Message: "busy"})
		}
	}
}

func (c *Conn) notified(m message) {
	switch m.Method {
	case "session/update":
		var n SessionNotification
		if json.Unmarshal(m.Params, &n) == nil {
			c.h.Update(n)
		}
	case "$/cancel_request":
		var p struct {
			RequestID json.RawMessage `json:"requestId"`
		}
		if json.Unmarshal(m.Params, &p) == nil {
			c.unpin("perm:" + string(p.RequestID))
			c.mu.Lock()
			s, ok := c.serving[string(p.RequestID)]
			c.mu.Unlock()
			if ok {
				s.cancel(context.Canceled)
			}
		}
	}
}

// request is a request of the agent's taken in: a permission request
// being answered, or what to refuse it with.
type request struct {
	r      RequestPermissionRequest
	ctx    context.Context
	refuse *RPCError
}

// admit takes in a request of the agent's. The client offers no files and
// no terminals, so asking permission is all it answers. A permission
// request is answered with a ctx its cancel, or Cancel, ends: already
// ended where its turn was cancelled; nil, the connection has ended.
func (c *Conn) admit(m message) *request {
	if m.Method != "session/request_permission" {
		return &request{refuse: &RPCError{Code: codeMethodNotFound, Message: "method not found: " + m.Method}}
	}
	if c.answered[string(m.ID)] {
		c.unpin("perm:" + string(m.ID))
		return nil
	}
	var r RequestPermissionRequest
	if err := json.Unmarshal(m.Params, &r); err != nil {
		return &request{refuse: &RPCError{Code: codeInvalidParams, Message: err.Error()}}
	}
	ctx, cancel := context.WithCancelCause(context.Background())
	c.mu.Lock()
	if c.err != nil {
		c.mu.Unlock()
		cancel(c.err)
		return nil
	}
	if t := c.turns[r.SessionID]; t != nil && t.cancelled {
		cancel(context.Canceled)
	}
	c.serving[string(m.ID)] = serving{session: r.SessionID, cancel: cancel}
	c.mu.Unlock()
	c.pin("perm:"+string(m.ID), append(bytes.Clone(m.raw), '\n'))
	return &request{r: r, ctx: ctx}
}

// answer answers a request admit took in.
func (c *Conn) answer(m message, q *request) {
	switch {
	case q == nil:
		return
	case q.refuse != nil:
		c.reply(m.ID, nil, q.refuse)
		return
	}
	defer func() {
		c.mu.Lock()
		s, ok := c.serving[string(m.ID)]
		delete(c.serving, string(m.ID))
		c.mu.Unlock()
		if ok {
			s.cancel(nil)
		}
	}()
	o, err := c.h.RequestPermission(q.ctx, q.r)
	if c.isDetach(q.ctx) || c.isDetachErr(err) {
		return
	}
	if err != nil || q.ctx.Err() != nil {
		o = Outcome{}
	}
	c.unpin("perm:" + string(m.ID))
	c.reply(m.ID, o, nil)
}

// cancelServing cancels the requests of session's being answered, which
// then answer cancelled, and those of its turn still to come.
func (c *Conn) cancelServing(session string) {
	var unpin []string
	c.mu.Lock()
	if t := c.turns[session]; t != nil {
		t.cancelled = true
	}
	for id, s := range c.serving {
		if s.session == session {
			unpin = append(unpin, id)
			s.cancel(context.Canceled)
		}
	}
	c.mu.Unlock()
	for _, id := range unpin {
		c.unpin("perm:" + id)
	}
}

func (c *Conn) reply(id json.RawMessage, result any, rpcErr *RPCError) {
	m := map[string]any{"jsonrpc": "2.0", "id": id}
	if rpcErr != nil {
		m["error"] = rpcErr
	} else {
		m["result"] = result
	}
	if err := c.write(context.Background(), m); err != nil && !errors.Is(err, ErrTooLarge) {
		c.Close(err)
	} else if err != nil {
		c.reply(id, nil, &RPCError{Code: codeInternal, Message: "answer too large"})
	}
}

// write writes m, giving up when ctx ends first. A write under way then
// gets writeGrace to finish: the agent may have taken the whole message.
// One still stuck cannot be taken back, so it ends the connection, which
// also ends the write.
func (c *Conn) write(ctx context.Context, m any) error {
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	if len(b)+1 > MaxMessage {
		return ErrTooLarge
	}
	b = append(b, '\n')
	select {
	case c.wsem <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	case <-c.done:
		return c.Err()
	}
	defer func() { <-c.wsem }()
	select {
	case <-c.done:
		return c.Err()
	default:
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// Exactly one of the write and its time limit settles it, and either
	// closes the connection before wsem lets another message follow.
	var settled atomic.Bool
	written := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		select {
		case <-written:
		case <-time.After(writeGrace):
			if settled.CompareAndSwap(false, true) {
				c.Close(fmt.Errorf("acp: a message was left half written: %w", ctx.Err()))
			}
		}
	})
	defer stop()
	_, err = c.w.Write(b)
	inTime := settled.CompareAndSwap(false, true)
	close(written)
	if !inTime {
		<-c.done
		return c.Err()
	}
	if err == nil {
		return nil
	}
	if ended := ctx.Err(); ended != nil {
		c.Close(fmt.Errorf("acp: a message was left half written: %w", ended))
		return c.Err()
	}
	c.Close(err)
	return err
}

// Call calls method with params and decodes its result into result, unless
// nil. It gives up when ctx ends, leaving the agent's answer unread.
func (c *Conn) Call(ctx context.Context, method string, params, result any) error {
	return c.call(ctx, method, params, result, nil)
}

// call is Call, running answered, if set, as a successful answer comes:
// before any message after it is handled.
func (c *Conn) call(ctx context.Context, method string, params, result any, answered func()) error {
	o, err := c.send(ctx, method, params, answered, nil)
	if err != nil {
		return err
	}
	defer o.release()
	select {
	case a := <-o.ch:
		return a.decode(method, result)
	case <-ctx.Done():
		o.forget()
		return ctx.Err()
	}
}

// outgoing is a call sent and not yet answered.
type outgoing struct {
	ch      chan answer
	forget  func()
	release func()
}

func (a answer) decode(method string, result any) error {
	if a.err != nil || result == nil {
		return a.err
	}
	if err := json.Unmarshal(a.result, result); err != nil {
		return fmt.Errorf("acp: %s: %w", method, err)
	}
	return nil
}

// send sends a call, unless ctx ends first; release, once it is
// answered or given up, frees its place among the calls open. onID, if set,
// runs with the allocated request ID before the message is written.
func (c *Conn) send(ctx context.Context, method string, params any, answered func(), onID func(int64)) (outgoing, error) {
	select {
	case c.calls <- struct{}{}:
	case <-ctx.Done():
		return outgoing{}, ctx.Err()
	case <-c.done:
		return outgoing{}, c.Err()
	}
	release := func() { <-c.calls }
	ch := make(chan answer, 1)
	c.mu.Lock()
	if c.err != nil {
		err := c.err
		c.mu.Unlock()
		release()
		return outgoing{}, err
	}
	c.next++
	id := c.next
	c.pending[id] = waiting{ch: ch, answered: answered}
	c.mu.Unlock()
	forget := func() {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
	}
	if onID != nil {
		onID(id)
	}
	if err := c.write(ctx, map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params}); err != nil {
		forget()
		release()
		if !errors.Is(err, ErrTooLarge) && ctx.Err() == nil {
			c.Close(err)
		}
		return outgoing{}, err
	}
	return outgoing{ch: ch, forget: forget, release: release}, nil
}

// begin marks a turn of session's running until the end it returns.
func (c *Conn) begin(session string) (end func()) {
	t := &turn{}
	c.mu.Lock()
	c.turns[session] = t
	c.mu.Unlock()
	return func() {
		c.mu.Lock()
		if c.turns[session] == t {
			delete(c.turns, session)
		}
		c.mu.Unlock()
	}
}

// Notify sends method with params, expecting no answer, giving up when
// ctx ends.
func (c *Conn) Notify(ctx context.Context, method string, params any) error {
	err := c.write(ctx, map[string]any{"jsonrpc": "2.0", "method": method, "params": params})
	if err != nil && !errors.Is(err, ErrTooLarge) && ctx.Err() == nil {
		c.Close(err)
	}
	return err
}
