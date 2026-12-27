// Package agentplugin runs an agent as a plugin, a process of its own
// speaking the agent plugin protocol (see agent_plugin.proto): Plugin is
// the Node's side, an app.Agent; Serve is the plugin's.
package agentplugin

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

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/internal/turnctx"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

const (
	// maxLine bounds a message, a line of JSON.
	maxLine = 64 << 20
	// maxServing bounds the calls a side answers at once.
	maxServing = 256

	codeMethodNotFound = -32601
	codeInvalidParams  = -32602
	codeFailed         = -32000

	cancelMethod = "$/cancel"
)

// The kinds an error's data names, for the errors the Node acts on.
var kinds = []struct {
	kind string
	err  error
}{
	{"turn_stopped", app.ErrTurnStopped},
	{"oauth_expired", app.ErrOAuthExpired},
	{"oauth_revoked", app.ErrOAuthRevoked},
	{"signed_out", app.ErrSignedOut},
	{"earlier_work", app.ErrEarlierWork},
	{"model_unavailable", app.ErrModelUnavailable},
	{"effort_required", app.ErrEffortRequired},
	{"before_no_balance", app.ErrBeforeNoBalance},
	{"before_revoked", app.ErrBeforeRevoked},
	{"before_limited", app.ErrBeforeLimited},
	{"transient", app.ErrTransient},
	{"no_turn", app.ErrNoTurn},
	{"steer_refused", errSteerRefused},
	{"lost_track", app.ErrLostTrack},
	{"fork_point", app.ErrForkPoint},
	{"wakes_unknown", app.ErrWakesUnknown},
	{"wakes_durable", app.ErrWakesDurable},
	{"canceled", context.Canceled},
}

// These errors attest that the prompt never reached the agent. Only some
// of them are grounds for trying another member of an account pool.
func refusedBeforeSubmission(err error) bool {
	return app.RejectedBeforeExecution(err) || errors.Is(err, app.ErrEarlierWork) ||
		errors.Is(err, app.ErrModelUnavailable) || errors.Is(err, app.ErrEffortRequired)
}

type message struct {
	frame   []byte
	JSONRPC string          `json:"jsonrpc"`
	ID      *int64          `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *wireError      `json:"error,omitempty"`
}

type wireError struct {
	Code    int       `json:"code"`
	Message string    `json:"message"`
	Data    *errorTag `json:"data,omitempty"`
}

type errorTag struct {
	Kind      string `json:"kind"`
	SignedOut bool   `json:"signed_out,omitempty"`
}

// remoteError is an error the other side answered with: its message, and
// the error it stands for where its kind names one.
type remoteError struct {
	code int
	msg  string
	is   error
}

func (e *remoteError) Error() string { return e.msg }
func (e *remoteError) Unwrap() error { return e.is }

// errNotFound says the other side has no such method.
var errNotFound = errors.New("agentplugin: no such method")

// errTooLong says a message would run over maxLine.
var errTooLong = fmt.Errorf("agentplugin: a message over %d bytes", maxLine)

// ErrStopped says the plugin's process ended while a call was open.
var ErrStopped = fmt.Errorf("agentplugin: the agent's plugin stopped: %w", app.ErrTransient)

// handler answers a call, or a notification whose answer is dropped.
type handler func(ctx context.Context, method string, params json.RawMessage) (proto.Message, error)

// conn is one side of the conversation; either side calls the other.
type conn struct {
	r      *bufio.Reader
	handle handler
	// arrive, set, sees each call as it is read, in the order the other
	// side sent them, before any is answered, and says what answers it in
	// handle's place; one it refuses is answered with why, and never
	// handled. answered is false for a notification. It must not block.
	arrive func(method string, params json.RawMessage, answered bool) (handler, error)

	writing chan struct{}
	w       io.Writer

	next atomic.Int64

	// Only the Node owns the plugin process.
	abort func()

	mu       sync.Mutex
	pending  map[int64]chan *message
	serving  map[int64]context.CancelCauseFunc
	inbound  map[int64]*inbound
	outbound map[int64]*outbound
	err      error
	done     chan struct{}
	finished sync.WaitGroup
}

func newConn(r io.Reader, w io.Writer, handle handler) *conn {
	return &conn{
		r:        bufio.NewReaderSize(r, 64<<10),
		writing:  make(chan struct{}, 1),
		w:        w,
		handle:   handle,
		pending:  map[int64]chan *message{},
		serving:  map[int64]context.CancelCauseFunc{},
		inbound:  map[int64]*inbound{},
		outbound: map[int64]*outbound{},
		done:     make(chan struct{}),
	}
}

// stopped says the other side has stopped: calls now fail.
func (c *conn) stopped() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err != nil
}

// run reads until the other side stops, then fails what is open and
// returns why it stopped.
func (c *conn) run() error {
	var err error
	for {
		var line []byte
		if line, err = c.readLine(); err != nil {
			break
		}
		var m message
		if json.Unmarshal(line, &m) != nil || m.JSONRPC != "2.0" {
			err = errors.New("agentplugin: not a JSON-RPC message")
			break
		}
		if m.Method == "" {
			m.frame = line
		}
		if m.Method == "serve" {
			clear(line)
		}
		c.dispatch(&m)
	}
	if errors.Is(err, io.EOF) {
		err = ErrStopped
	}
	c.mu.Lock()
	c.err = err
	for _, cancel := range c.serving {
		cancel(err)
	}
	pending := c.pending
	c.pending = map[int64]chan *message{}
	c.mu.Unlock()
	for _, ch := range pending {
		close(ch)
	}
	close(c.done)
	c.finished.Wait()
	return err
}

func (c *conn) readLine() ([]byte, error) {
	var buf []byte
	for {
		part, err := c.r.ReadSlice('\n')
		if len(buf)+len(part) > maxLine {
			return nil, fmt.Errorf("agentplugin: a message over %d bytes", maxLine)
		}
		buf = append(buf, part...)
		if err == nil {
			return bytes.TrimSpace(buf), nil
		}
		if !errors.Is(err, bufio.ErrBufferFull) {
			return nil, err
		}
	}
}

func (c *conn) dispatch(m *message) {
	switch {
	case m.Method == cancelMethod:
		var in apppb.PluginCancel
		if protojson.Unmarshal(m.Params, &in) != nil {
			return
		}
		c.mu.Lock()
		cancel := c.serving[in.GetId()]
		c.mu.Unlock()
		if cancel != nil {
			cause := context.Canceled
			if in.GetDetached() {
				cause = app.ErrDetached
			}
			cancel(cause)
		}
	case m.Method == chunkMethod:
		c.chunk(m.Params)
	case m.Method == creditMethod:
		c.credit(m.Params)
	case m.Method != "":
		c.serve(m)
	case m.ID != nil:
		c.mu.Lock()
		ch := c.pending[*m.ID]
		delete(c.pending, *m.ID)
		delete(c.inbound, *m.ID)
		c.mu.Unlock()
		if ch != nil {
			ch <- m
		}
	}
}

func (c *conn) serve(m *message) {
	handle := c.handle
	var refused error
	if c.arrive != nil {
		handle, refused = c.arrive(m.Method, m.Params, m.ID != nil)
	}
	ctx, cancel := context.WithCancelCause(context.Background())
	c.mu.Lock()
	if m.ID != nil {
		if len(c.serving) >= maxServing {
			c.mu.Unlock()
			cancel(nil)
			c.reply(*m.ID, nil, errors.New("agentplugin: too many calls at once"))
			return
		}
		c.serving[*m.ID] = cancel
		ctx = context.WithValue(ctx, callKey{}, *m.ID)
	}
	c.finished.Add(1)
	c.mu.Unlock()
	go func() {
		defer c.finished.Done()
		var res proto.Message
		err := refused
		if err == nil {
			res, err = handle(ctx, m.Method, m.Params)
		}
		if m.Method == "steer" {
			err = steeringReply(err)
		}
		if m.ID == nil {
			cancel(nil)
			return
		}
		c.mu.Lock()
		delete(c.serving, *m.ID)
		c.mu.Unlock()
		cancel(nil)
		c.reply(*m.ID, res, err)
	}()
}

func (c *conn) reply(id int64, res proto.Message, err error) {
	out := message{JSONRPC: "2.0", ID: &id}
	if err != nil {
		out.Error = toWire(err)
	} else {
		if res == nil {
			res = &apppb.PluginEmpty{}
		}
		b, merr := protojson.Marshal(res)
		if merr != nil {
			out.Error = toWire(merr)
		} else {
			out.Result = b
		}
	}
	// An answer too long to send is answered with why, not dropped: the
	// call waits for its answer.
	if err := c.write(&out); errors.Is(err, errTooLong) {
		_ = c.write(&message{JSONRPC: "2.0", ID: &id, Error: toWire(err)})
	}
}

func (c *conn) write(m *message) error {
	return c.writeContext(context.Background(), m)
}

func (c *conn) writeContext(ctx context.Context, m *message) error {
	b, err := m.encode()
	if m.Method == "serve" {
		defer clear(b)
	}
	if err != nil {
		return err
	}
	if len(b) > maxLine {
		return errTooLong
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case c.writing <- struct{}{}:
	}
	if err := ctx.Err(); err != nil {
		<-c.writing
		return err
	}
	if c.abort != nil && ctx.Done() != nil {
		return c.writeCancellable(ctx, m, b)
	}
	defer func() { <-c.writing }()
	if c.abort == nil {
		_, err = c.w.Write(b)
		return err
	}
	return c.writePipe(b)
}

// A partially written frame cannot be withdrawn. Time only the active
// pipe write, renewing the deadline after each completed chunk. A caller
// cancelling while queued must never abort another session's write.
func (c *conn) writePipe(b []byte) error {
	for len(b) != 0 {
		part := b[:min(len(b), 64<<10)]
		timer := time.AfterFunc(10*time.Second, c.abort)
		n, err := c.w.Write(part)
		if !timer.Stop() {
			c.abort()
			return ErrStopped
		}
		if err != nil || n != len(part) {
			c.abort()
			if err == nil {
				return io.ErrShortWrite
			}
			return err
		}
		b = b[n:]
	}
	return nil
}

// encode is m as a line of JSON. Its params and result go in as they are:
// protojson made them, compact, and encoding/json would read through
// them, megabytes for a read, only to check them again.
//
// The line is sized up front and never grows: a serve's params hold a seal
// key, and a grown line would leave a copy behind that write cannot clear.
func (m *message) encode() ([]byte, error) {
	var name, e []byte
	var err error
	if m.Method != "" {
		if name, err = json.Marshal(m.Method); err != nil {
			return nil, err
		}
	}
	if m.Error != nil {
		if e, err = json.Marshal(m.Error); err != nil {
			return nil, err
		}
	}
	var id []byte
	if m.ID != nil {
		id = strconv.AppendInt(nil, *m.ID, 10)
	}
	size := len(`{"jsonrpc":"2.0"}`+"\n") + len(m.Params) + len(m.Result)
	for _, part := range []struct {
		key   string
		value []byte
	}{{`,"id":`, id}, {`,"method":`, name}, {`,"params":`, m.Params}, {`,"result":`, m.Result}, {`,"error":`, e}} {
		if len(part.value) > 0 {
			size += len(part.key)
		}
	}
	size += len(id) + len(name) + len(e)
	b := make([]byte, 0, size)
	b = append(b, `{"jsonrpc":"2.0"`...)
	if id != nil {
		b = append(append(b, `,"id":`...), id...)
	}
	if name != nil {
		b = append(append(b, `,"method":`...), name...)
	}
	if len(m.Params) > 0 {
		b = append(append(b, `,"params":`...), m.Params...)
	}
	if len(m.Result) > 0 {
		b = append(append(b, `,"result":`...), m.Result...)
	}
	if e != nil {
		b = append(append(b, `,"error":`...), e...)
	}
	return append(b, "}\n"...), nil
}

func followsTurn(method string) bool {
	switch method {
	case "turn", "reattach", "follow-woken":
		return true
	}
	return false
}

// call calls method with in, filling out with its result. Cancelling ctx
// tells the other side to give the call up. Except for cancellable reads, steering,
// its failed turn and detach, the call waits for the answer. A compaction can still
// bind its native turn id on the way out, before its reply releases out.
func (c *conn) call(ctx context.Context, method string, in, out proto.Message) error {
	params, err := protojson.Marshal(in)
	if req, ok := in.(*apppb.PluginServe); ok {
		clear(req.GetTurn().GetSealKey())
		defer clear(params)
	}
	if err != nil {
		return err
	}
	id := c.next.Add(1)
	ch := make(chan *message, 1)
	c.mu.Lock()
	if c.err != nil {
		err := c.err
		c.mu.Unlock()
		return err
	}
	c.pending[id] = ch
	c.mu.Unlock()
	writeCtx := context.Background()
	read := method == "transcript" || method == "read" || method == "models" || method == "account-models"
	if method == "compact" {
		// Already submitted, compaction must still bind its native turn
		// during shutdown. Only an uncertain steer can abandon this write.
		writeCtx = turnctx.SteeringFailure(ctx)
	} else if read || method == "steer" || followsTurn(method) {
		writeCtx = ctx
	}
	if err := c.writeContext(writeCtx, &message{JSONRPC: "2.0", ID: &id, Method: method, Params: params}); err != nil {
		c.forget(id)
		return err
	}
	var m *message
	select {
	case m = <-ch:
	case <-ctx.Done():
		detached := errors.Is(context.Cause(ctx), app.ErrDetached)
		cancel := &apppb.PluginCancel{Id: id, Detached: detached}
		failure := turnctx.SteeringFailure(ctx)
		if read || method == "steer" || failure.Err() != nil || errors.Is(context.Cause(ctx), app.ErrSteerUnconfirmed) {
			c.forget(id)
			c.cancelCall(cancel)
			if read {
				return context.Cause(ctx)
			}
			return app.ErrSteerUnconfirmed
		}
		c.cancelAwaited(failure, cancel)
		if detached {
			if method == "compact" {
				select {
				case <-ch:
				case <-failure.Done():
					c.forget(id)
				}
			} else {
				c.forget(id)
			}
			return context.Cause(ctx)
		}
		select {
		case m = <-ch:
		case <-failure.Done():
			c.forget(id)
			return app.ErrSteerUnconfirmed
		}
	}
	if read && ctx.Err() != nil {
		return context.Cause(ctx)
	}
	if m == nil {
		c.mu.Lock()
		defer c.mu.Unlock()
		return c.err
	}
	if method == "steer" {
		if ctx.Err() != nil {
			return app.ErrSteerUnconfirmed
		}
		return m.steeringReceipt(out)
	}
	if m.Error != nil {
		return fromWire(m.Error)
	}
	if out == nil {
		return nil
	}
	return protojson.UnmarshalOptions{DiscardUnknown: true}.Unmarshal(m.Result, out)
}

// A user stop normally waits for delivery. If steering fails meanwhile,
// give the cancellation the same one-second grace as an advisory stop.
func (c *conn) cancelAwaited(failure context.Context, cancel *apppb.PluginCancel) {
	if failure.Done() == nil {
		c.notify(cancelMethod, cancel)
		return
	}
	notify, stop := context.WithCancel(context.Background())
	defer stop()
	defer context.AfterFunc(failure, func() {
		time.AfterFunc(time.Second, stop)
	})()
	c.notifyContext(notify, cancelMethod, cancel)
}

// Advisory cancellation cannot hold up a caller behind another write.
func (c *conn) cancelCall(cancel *apppb.PluginCancel) {
	notify, stop := context.WithTimeout(context.Background(), time.Second)
	defer stop()
	c.notifyContext(notify, cancelMethod, cancel)
}

func (c *conn) forget(id int64) {
	c.mu.Lock()
	delete(c.pending, id)
	c.mu.Unlock()
}

func (c *conn) notify(method string, in proto.Message) {
	c.notifyContext(context.Background(), method, in)
}

func (c *conn) notifyContext(ctx context.Context, method string, in proto.Message) {
	params, err := protojson.Marshal(in)
	if err != nil {
		return
	}
	_ = c.writeContext(ctx, &message{JSONRPC: "2.0", Method: method, Params: params})
}

// Older plugins also reported lost replies as no_turn. Only an explicit
// pre-delivery refusal may authorize another attempt.
var errSteerRefused = errors.New("steering not accepted")

func steeringFromWire(e *wireError) error {
	if e.Code == codeFailed && e.Data != nil && e.Data.Kind == "steer_refused" {
		return app.ErrNoTurn
	}
	return app.ErrSteerUnconfirmed
}

func steeringReply(err error) error {
	if err == nil {
		return nil
	}
	if err == app.ErrNoTurn {
		return errSteerRefused
	}
	return app.ErrSteerUnconfirmed
}

func toWire(err error) *wireError {
	out := &wireError{Code: codeFailed, Message: err.Error()}
	var r *remoteError
	switch {
	case errors.Is(err, errNotFound):
		out.Code = codeMethodNotFound
	case errors.As(err, &r) && r.code == codeInvalidParams:
		out.Code = codeInvalidParams
	}
	for _, k := range kinds {
		if errors.Is(err, k.err) {
			out.Data = &errorTag{Kind: k.kind}
			if k.err == app.ErrOAuthExpired || k.err == app.ErrOAuthRevoked {
				out.Data.SignedOut = errors.Is(err, app.ErrSignedOut)
			}
			break
		}
	}
	return out
}

func fromWire(e *wireError) error {
	out := &remoteError{code: e.Code, msg: e.Message}
	if e.Code == codeMethodNotFound {
		out.is = errNotFound
	}
	if e.Data != nil {
		for _, k := range kinds {
			if k.kind == e.Data.Kind {
				out.is = k.err
				if e.Data.SignedOut && (k.err == app.ErrOAuthExpired || k.err == app.ErrOAuthRevoked) {
					out.is = errors.Join(k.err, app.ErrSignedOut)
				}
			}
		}
	}
	return out
}

// invalid is an error for params that do not parse.
func invalid(err error) error {
	return &remoteError{code: codeInvalidParams, msg: "invalid params: " + err.Error()}
}

// decode reads params into in.
func decode(params json.RawMessage, in proto.Message) error {
	if len(params) == 0 {
		return nil
	}
	if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(params, in); err != nil {
		return invalid(err)
	}
	return nil
}
