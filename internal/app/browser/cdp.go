package browser

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"sync"
)

const (
	// maxMessage bounds one message from the browser; a screenshot of a
	// large page is the biggest.
	maxMessage = 64 << 20
	// maxCalls bounds the calls awaiting a reply.
	maxCalls = 256
)

// ErrClosed is returned once the browser has gone.
var ErrClosed = errors.New("browser: closed")

// Event is a DevTools event, of the page session it names, if any.
type Event struct {
	Method  string
	Session string
	Params  json.RawMessage
}

// Error is the browser's refusal of a call.
type Error struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *Error) Error() string { return fmt.Sprintf("browser: %s (%d)", e.Message, e.Code) }

type message struct {
	ID      int64           `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Session string          `json:"sessionId,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *Error          `json:"error,omitempty"`
}

type reply struct {
	result json.RawMessage
	err    error
}

// conn speaks the DevTools protocol, over the browser's pipe or its
// WebSocket.
type conn struct {
	send   func([]byte) error
	wmu    sync.Mutex
	mu     sync.Mutex
	next   int64
	calls  map[int64]chan reply
	done   chan struct{}
	err    error
	events func(Event)
}

// pipeConn speaks over the browser's pipe, where each message ends in a
// NUL byte.
func pipeConn(r io.Reader, w io.Writer, events func(Event)) *conn {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64<<10), maxMessage)
	sc.Split(func(data []byte, atEOF bool) (int, []byte, error) {
		if i := bytes.IndexByte(data, 0); i >= 0 {
			return i + 1, data[:i], nil
		}
		if atEOF && len(data) > 0 {
			return 0, nil, io.ErrUnexpectedEOF
		}
		return 0, nil, nil
	})
	next := func() ([]byte, error) {
		if sc.Scan() {
			return sc.Bytes(), nil
		}
		if err := sc.Err(); err != nil {
			return nil, err
		}
		return nil, ErrClosed
	}
	send := func(msg []byte) error {
		_, err := w.Write(append(msg, 0))
		return err
	}
	return newConn(next, send, events)
}

// newConn reads messages from next until it fails, passing events to
// events, which must not block, and sends calls with send.
func newConn(next func() ([]byte, error), send func([]byte) error, events func(Event)) *conn {
	// Its calls are numbered from anywhere a browser takes, within 32
	// bits: a held browser's replies to a Node before are not taken for
	// this one's.
	c := &conn{send: send, next: rand.Int64N(1 << 30), calls: map[int64]chan reply{}, done: make(chan struct{}), events: events}
	go c.read(next)
	return c
}

func (c *conn) read(next func() ([]byte, error)) {
	var err error
	for {
		var data []byte
		if data, err = next(); err != nil {
			break
		}
		var m message
		if json.Unmarshal(data, &m) != nil {
			continue
		}
		if m.ID != 0 {
			c.mu.Lock()
			ch := c.calls[m.ID]
			delete(c.calls, m.ID)
			c.mu.Unlock()
			if ch != nil {
				if m.Error != nil {
					ch <- reply{err: m.Error}
				} else {
					ch <- reply{result: m.Result}
				}
			}
			continue
		}
		if m.Method != "" && c.events != nil {
			c.events(Event{Method: m.Method, Session: m.Session, Params: m.Params})
		}
	}
	if errors.Is(err, io.EOF) {
		err = ErrClosed
	}
	c.mu.Lock()
	c.err = err
	for id, ch := range c.calls {
		ch <- reply{err: err}
		delete(c.calls, id)
	}
	c.mu.Unlock()
	close(c.done)
}

// call sends method to the page session (or the browser, with none) and
// waits for its result, decoded into out if given.
func (c *conn) call(ctx context.Context, session, method string, params, out any) error {
	raw, err := json.Marshal(params)
	if err != nil {
		return err
	}
	if params == nil {
		raw = nil
	}
	ch := make(chan reply, 1)
	c.mu.Lock()
	if c.err != nil {
		c.mu.Unlock()
		return c.err
	}
	if len(c.calls) >= maxCalls {
		c.mu.Unlock()
		return errors.New("browser: too many calls waiting")
	}
	c.next++
	id := c.next
	c.calls[id] = ch
	c.mu.Unlock()
	msg, err := json.Marshal(message{ID: id, Method: method, Session: session, Params: raw})
	if err == nil {
		c.wmu.Lock()
		err = c.send(msg)
		c.wmu.Unlock()
	}
	if err != nil {
		c.forget(id)
		return err
	}
	select {
	case r := <-ch:
		if r.err != nil || out == nil {
			return r.err
		}
		return json.Unmarshal(r.result, out)
	case <-ctx.Done():
		c.forget(id)
		return ctx.Err()
	}
}

func (c *conn) forget(id int64) {
	c.mu.Lock()
	delete(c.calls, id)
	c.mu.Unlock()
}
