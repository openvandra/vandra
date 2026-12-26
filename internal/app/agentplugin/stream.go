package agentplugin

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

// A stream carries what a call reads a chunk at a time, from the side
// answering it to the side that called: each chunk is a "stream/chunk"
// notification naming the call, and the call is answered once the last
// is sent. A chunk is sent only into room the caller has granted: window
// chunks to begin with, one more with each "stream/credit". So neither
// side holds more than window chunks of a stream, and other calls and
// answers pass between its chunks.
const (
	chunkMethod  = "stream/chunk"
	creditMethod = "stream/credit"
	// maxWindow bounds the chunks of a stream on their way at once.
	maxWindow = 4
)

// errOverrun says a plugin sent a chunk of a stream it had no room for.
var errOverrun = errors.New("agentplugin: a stream's chunk sent beyond its window")

// errStalled says a stream sent no chunk for too long.
var errStalled = errors.New("agentplugin: a stream stalled")

// inbound is a stream being read: the chunks come and not yet taken, at
// most its window; room is how many more it has granted, under the conn's
// lock, and over is closed once a chunk came beyond it.
type inbound struct {
	chunks chan *apppb.PluginChunk
	room   int
	over   chan struct{}
}

// outbound is a stream being sent: a token in credit for each chunk the
// other side has room for.
type outbound struct {
	credit chan struct{}
}

// callKey is the context key of the JSON-RPC id of the call served.
type callKey struct{}

// chunk takes a chunk of a stream as it is read, in order.
func (c *conn) chunk(params json.RawMessage) {
	ch := &apppb.PluginChunk{}
	if (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(params, ch) != nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	s := c.inbound[ch.GetStream()]
	switch {
	case s == nil:
		// Given up, or never asked for.
	case s.room > 0:
		s.room--
		s.chunks <- ch
	default:
		select {
		case <-s.over:
		default:
			close(s.over)
		}
	}
}

// credit takes the room the other side grants a stream being sent.
func (c *conn) credit(params json.RawMessage) {
	var in apppb.PluginCredit
	if (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(params, &in) != nil {
		return
	}
	c.mu.Lock()
	s := c.outbound[in.GetStream()]
	c.mu.Unlock()
	if s == nil {
		return
	}
	for range min(in.GetChunks(), maxWindow) {
		select {
		case s.credit <- struct{}{}:
		default:
		}
	}
}

// stream calls method with in, which grants the first window chunks, and
// gives each chunk the answer streams to each, in order, until it is
// answered. An error each returns, ctx's end, or no chunk for stall, gives
// the stream up.
func (c *conn) stream(ctx context.Context, method string, in proto.Message, window int, stall time.Duration, each func(*apppb.PluginChunk) error) error {
	params, err := protojson.Marshal(in)
	if err != nil {
		return err
	}
	id := c.next.Add(1)
	reply := make(chan *message, 1)
	s := &inbound{chunks: make(chan *apppb.PluginChunk, window), room: window, over: make(chan struct{})}
	c.mu.Lock()
	if c.err != nil {
		err := c.err
		c.mu.Unlock()
		return err
	}
	c.pending[id] = reply
	c.inbound[id] = s
	c.mu.Unlock()
	// Drop both registrations before sending cancellation. A peer may
	// ignore it or deliver the remaining window and reply much later.
	unregister := func() {
		c.mu.Lock()
		delete(c.pending, id)
		delete(c.inbound, id)
		c.mu.Unlock()
	}
	write := func(m *message) error {
		budget, stop := context.WithTimeoutCause(ctx, stall, errStalled)
		defer stop()
		err := c.writeContext(budget, m)
		if err != nil && budget.Err() != nil {
			return context.Cause(budget)
		}
		return err
	}
	if err := write(&message{JSONRPC: "2.0", ID: &id, Method: method, Params: params}); err != nil {
		unregister()
		return err
	}
	giveUp := func(err error) error {
		unregister()
		c.cancelCall(&apppb.PluginCancel{Id: id})
		return err
	}
	take := func(ch *apppb.PluginChunk) error {
		if ctx.Err() != nil {
			return context.Cause(ctx)
		}
		select {
		case <-s.over:
			return errOverrun
		default:
		}
		return each(ch)
	}
	timer := time.NewTimer(stall)
	defer timer.Stop()
	for {
		select {
		case ch := <-s.chunks:
			if err := take(ch); err != nil {
				return giveUp(err)
			}
			c.mu.Lock()
			if c.inbound[id] == nil {
				// The final reply arrived while each held this chunk.
				c.mu.Unlock()
				continue
			}
			s.room++
			c.mu.Unlock()
			credit, err := protojson.Marshal(&apppb.PluginCredit{Stream: id, Chunks: 1})
			if err != nil {
				return giveUp(err)
			}
			if err := write(&message{JSONRPC: "2.0", Method: creditMethod, Params: credit}); err != nil {
				return giveUp(err)
			}
			timer.Reset(stall)
		case <-s.over:
			return giveUp(errOverrun)
		case <-timer.C:
			return giveUp(errStalled)
		case <-ctx.Done():
			return giveUp(context.Cause(ctx))
		case m := <-reply:
			unregister()
			if ctx.Err() != nil {
				return context.Cause(ctx)
			}
			select {
			case <-s.over:
				return errOverrun
			default:
			}
			// Only chunks received before the reply remain. No more credits.
			for len(s.chunks) > 0 {
				if err := take(<-s.chunks); err != nil {
					return err
				}
			}
			if m == nil {
				c.mu.Lock()
				defer c.mu.Unlock()
				return c.err
			}
			if m.Error != nil {
				return fromWire(m.Error)
			}
			return nil
		}
	}
}

// send streams to the caller of the call ctx serves the chunks next makes,
// each once there is room for it, until next has none.
func (c *conn) send(ctx context.Context, window uint32, next func() (*apppb.PluginChunk, error)) error {
	id, ok := ctx.Value(callKey{}).(int64)
	if !ok {
		return errors.New("agentplugin: a stream answers a call")
	}
	s := &outbound{credit: make(chan struct{}, maxWindow)}
	for range min(window, maxWindow) {
		s.credit <- struct{}{}
	}
	c.mu.Lock()
	c.outbound[id] = s
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		delete(c.outbound, id)
		c.mu.Unlock()
	}()
	for {
		// The reader can give up without getting a cancellation through
		// a busy writer. Bound each wait independently of connection life.
		select {
		case <-s.credit:
		case <-ctx.Done():
			return context.Cause(ctx)
		case <-time.After(callTimeout):
			return errStalled
		}
		ch, err := next()
		if err != nil || ch == nil {
			return err
		}
		ch.Stream = id
		params, err := protojson.Marshal(ch)
		if err != nil {
			return err
		}
		if err := c.write(&message{JSONRPC: "2.0", Method: chunkMethod, Params: params}); err != nil {
			return err
		}
	}
}
