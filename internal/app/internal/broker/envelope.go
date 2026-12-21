package broker

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"sync"
	"time"
)

const MaxLine = 1 << 20

type frame struct {
	Version string          `json:"jsonrpc"`
	ID      uint64          `json:"id"`
	Method  Method          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   json.RawMessage `json:"error,omitempty"`
}

type exchange struct {
	sent, received time.Time
	id             uint64
	written        chan struct{}
	ctx            context.Context
	line           []byte
	answer         chan frame
}

type Envelope struct {
	instance *Instance
	conn     io.ReadWriteCloser
	queue    chan *exchange
	closed   chan struct{}
	once     sync.Once
	mu       sync.Mutex
	next     uint64
	pending  map[uint64]*exchange
}

func Connect(instance *Instance, conn io.ReadWriteCloser) *Envelope {
	link := &Envelope{instance: instance, conn: conn, queue: make(chan *exchange, Slots), closed: make(chan struct{}), pending: map[uint64]*exchange{}}
	go link.write()
	go link.read()
	return link
}

func (link *Envelope) Close() {
	link.once.Do(func() {
		close(link.closed)
		_ = link.conn.Close()
	})
}

func (link *Envelope) Invoke(parent context.Context, invocation Invocation, params json.RawMessage) (json.RawMessage, error) {
	if len(params) > MaxLine || !json.Valid(params) {
		return nil, ErrInvalid
	}
	var elapsed time.Duration
	invocation.wireTime = &elapsed
	return Call(parent, link.instance, invocation, func(ctx context.Context) (json.RawMessage, error) {
		link.mu.Lock()
		link.next++
		id := link.next
		request := &exchange{id: id, ctx: ctx, answer: make(chan frame, 1), written: make(chan struct{})}
		link.mu.Unlock()
		line, err := json.Marshal(frame{Version: "2.0", ID: id, Method: invocation.Method, Params: params})
		if err != nil || len(line) >= MaxLine {
			return nil, ErrInvalid
		}
		request.line = append(line, '\n')
		select {
		case <-link.closed:
			return nil, ErrUnavailable
		case link.queue <- request:
		default:
			return nil, ErrBusy
		}
		select {
		case <-link.closed:
			return nil, ErrUnavailable
		case reply := <-request.answer:
			select {
			case <-request.written:
			case <-link.closed:
				return nil, ErrUnavailable
			}
			if len(reply.Error) > 0 {
				return nil, ErrUnavailable
			}
			elapsed = max(time.Nanosecond, request.received.Sub(request.sent))
			return reply.Result, nil
		}
	})
}

func (link *Envelope) write() {
	defer link.Close()
	for {
		select {
		case <-link.closed:
			return
		case request := <-link.queue:
			deadline, _ := request.ctx.Deadline()
			if request.ctx.Err() != nil || !time.Now().Before(deadline) {
				close(request.written)
				request.answer <- frame{Error: json.RawMessage("null")}
				continue
			}
			link.mu.Lock()
			link.pending[request.id] = request
			link.mu.Unlock()
			stop := context.AfterFunc(request.ctx, link.Close)
			written, err := link.conn.Write(request.line)
			request.sent = time.Now()
			if !stop() || err != nil || written != len(request.line) || !time.Now().Before(deadline) {
				return
			}
			close(request.written)
		}
	}
}

func (link *Envelope) read() {
	defer link.Close()
	reader := bufio.NewReaderSize(link.conn, MaxLine)
	for {
		line, err := reader.ReadSlice('\n')
		received := time.Now()
		if err != nil {
			return
		}
		var reply frame
		if json.Unmarshal(line, &reply) != nil || reply.Version != "2.0" || reply.Method != "" || (reply.Result == nil) == (reply.Error == nil) {
			return
		}
		link.mu.Lock()
		request := link.pending[reply.ID]
		delete(link.pending, reply.ID)
		link.mu.Unlock()
		if request == nil {
			return
		}
		request.received = received
		request.answer <- reply
	}
}
