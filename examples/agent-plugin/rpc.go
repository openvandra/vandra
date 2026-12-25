package main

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
)

// maxLine bounds a message, one line of JSON.
const maxLine = 64 << 20

var (
	errNoMethod = errors.New("no such method")
	errParams   = errors.New("invalid params")
	errStopped  = errors.New("the Node closed the connection")
)

// message is a JSON-RPC 2.0 call, notification or answer.
type message struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      *int64          `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int        `json:"code"`
	Message string     `json:"message"`
	Data    *errorData `json:"data,omitempty"`
}

// errorData names an error the Node acts on by its kind.
type errorData struct {
	Kind string `json:"kind"`
}

func (e *rpcError) Error() string { return e.Message }

type handler func(ctx context.Context, id int64, method string, params json.RawMessage) (any, error)

// conn is the plugin's side of the conversation. Either side calls the
// other, and calls are answered in any order: each side numbers its own.
type conn struct {
	in     *bufio.Reader
	handle handler

	writing sync.Mutex
	out     io.Writer

	mu      sync.Mutex
	next    int64
	pending map[int64]chan *message      // calls made, by id
	serving map[int64]context.CancelFunc // calls being answered, by id
	credits map[int64]chan struct{}      // room for chunks, by stream
	calls   sync.WaitGroup
}

func newConn(in io.Reader, out io.Writer, handle handler) *conn {
	return &conn{in: bufio.NewReader(in), out: out, handle: handle,
		pending: map[int64]chan *message{}, serving: map[int64]context.CancelFunc{}, credits: map[int64]chan struct{}{}}
}

// run reads until the Node closes the plugin's input, which is how it asks
// the plugin to end, then gives up what is still running.
func (c *conn) run() error {
	ctx, stop := context.WithCancel(context.Background())
	defer func() {
		stop()
		c.calls.Wait()
	}()
	for {
		line, err := readLine(c.in)
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		var m message
		if err := json.Unmarshal(line, &m); err != nil {
			return err
		}
		c.take(ctx, &m)
	}
}

func readLine(r *bufio.Reader) ([]byte, error) {
	var line []byte
	for {
		part, err := r.ReadSlice('\n')
		if len(line)+len(part) > maxLine {
			return nil, errors.New("message too long")
		}
		line = append(line, part...)
		if !errors.Is(err, bufio.ErrBufferFull) {
			return bytes.TrimSpace(line), err
		}
	}
}

// take handles one message. It must not block: answering a call may take
// answers read here.
func (c *conn) take(ctx context.Context, m *message) {
	switch {
	case m.Method == "$/cancel":
		var in struct {
			ID int64 `json:"id,string"`
		}
		if json.Unmarshal(m.Params, &in) != nil {
			return
		}
		c.mu.Lock()
		cancel := c.serving[in.ID]
		c.mu.Unlock()
		if cancel != nil {
			cancel()
		}
	case m.Method == "stream/credit":
		var in struct {
			Stream int64 `json:"stream,string"`
			Chunks int   `json:"chunks"`
		}
		if json.Unmarshal(m.Params, &in) != nil {
			return
		}
		c.mu.Lock()
		room := c.credits[in.Stream]
		c.mu.Unlock()
		grant(room, in.Chunks)
	case m.Method != "" && m.ID != nil:
		c.serve(ctx, m)
	case m.Method == "" && m.ID != nil:
		c.mu.Lock()
		answer := c.pending[*m.ID]
		delete(c.pending, *m.ID)
		c.mu.Unlock()
		if answer != nil {
			answer <- m
		}
	}
}

// serve answers a call on a goroutine of its own.
func (c *conn) serve(ctx context.Context, m *message) {
	ctx, cancel := context.WithCancel(ctx)
	c.mu.Lock()
	c.serving[*m.ID] = cancel
	c.mu.Unlock()
	c.calls.Go(func() {
		result, err := c.handle(ctx, *m.ID, m.Method, m.Params)
		if result == nil {
			result = empty{} // an answer is an object, never null
		}
		c.mu.Lock()
		delete(c.serving, *m.ID)
		c.mu.Unlock()
		cancel()
		answer := &message{ID: m.ID}
		if err == nil {
			answer.Result, err = json.Marshal(result)
		}
		if err != nil {
			answer.Error = toWire(err)
		}
		_ = c.write(answer)
	})
}

// decode reads a call's params into in.
func decode(params json.RawMessage, in any) error {
	if err := json.Unmarshal(params, in); err != nil {
		return fmt.Errorf("%w: %w", errParams, err)
	}
	return nil
}

func toWire(err error) *rpcError {
	out := &rpcError{Code: -32000, Message: err.Error()}
	switch {
	case errors.Is(err, errNoMethod):
		out.Code = -32601
	case errors.Is(err, errParams):
		out.Code = -32602
	case errors.Is(err, context.Canceled):
		out.Data = &errorData{Kind: "canceled"}
	}
	return out
}

// call calls one of the Node's methods and waits for its answer.
func (c *conn) call(ctx context.Context, method string, in, out any) error {
	params, err := json.Marshal(in)
	if err != nil {
		return err
	}
	answer := make(chan *message, 1)
	c.mu.Lock()
	c.next++
	id := c.next
	c.pending[id] = answer
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
	}()
	if err := c.write(&message{ID: &id, Method: method, Params: params}); err != nil {
		return err
	}
	select {
	case <-ctx.Done():
		// The call given up is named by its id. A 64-bit number is a
		// string in protobuf's JSON form.
		c.notify("$/cancel", map[string]any{"id": strconv.FormatInt(id, 10)})
		return context.Cause(ctx)
	case m := <-answer:
		if m.Error != nil {
			return m.Error
		}
		if out == nil {
			return nil
		}
		return json.Unmarshal(m.Result, out)
	}
}

func (c *conn) notify(method string, in any) {
	if params, err := json.Marshal(in); err == nil {
		_ = c.write(&message{Method: method, Params: params})
	}
}

func (c *conn) write(m *message) error {
	m.JSONRPC = "2.0"
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	c.writing.Lock()
	defer c.writing.Unlock()
	if _, err := c.out.Write(append(b, '\n')); err != nil {
		return errStopped
	}
	return nil
}

// room is where the Node's grants for the chunks of stream id arrive, with
// window granted to begin with.
func (c *conn) room(id int64, window int) (room <-chan struct{}, done func()) {
	ch := make(chan struct{}, maxWindow)
	grant(ch, window)
	c.mu.Lock()
	c.credits[id] = ch
	c.mu.Unlock()
	return ch, func() {
		c.mu.Lock()
		delete(c.credits, id)
		c.mu.Unlock()
	}
}

// maxWindow is the most chunks of a stream the Node has room for at once.
const maxWindow = 4

func grant(room chan struct{}, chunks int) {
	for range min(chunks, maxWindow) {
		select {
		case room <- struct{}{}:
		default:
		}
	}
}
