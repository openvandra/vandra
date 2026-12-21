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
	end            func()
	sent, received time.Time
	id             uint64
	written        chan struct{}
	ctx            context.Context
	line           []byte
	answer         chan frame
}

type Envelope struct {
	host     func(context.Context, Method, json.RawMessage, bool) (json.RawMessage, string)
	workers  chan struct{}
	ctx      context.Context
	cancel   context.CancelFunc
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
	return ConnectHost(instance, conn, nil)
}

func ConnectHost(instance *Instance, conn io.ReadWriteCloser, host func(context.Context, Method, json.RawMessage, bool) (json.RawMessage, string)) *Envelope {
	link := &Envelope{instance: instance, conn: conn, queue: make(chan *exchange, Slots), closed: make(chan struct{}), pending: map[uint64]*exchange{}}
	link.ctx, link.cancel = context.WithCancel(context.Background())
	link.host = host
	link.workers = make(chan struct{}, Slots)
	go link.write()
	go link.read()
	return link
}

func (link *Envelope) Close() {
	link.once.Do(func() {
		link.cancel()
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
		return link.exchange(ctx, invocation.Method, params, nil, &elapsed)
	})
}

func (link *Envelope) Exchange(ctx context.Context, method Method, params json.RawMessage, end func()) (json.RawMessage, error) {
	chain, _ := ctx.Value(chainKey{}).([]*Instance)
	if len(chain) == 0 || chain[len(chain)-1] != link.instance || len(params) > MaxLine {
		return nil, ErrInvalid
	}
	return link.exchange(ctx, method, params, end, nil)
}

func (link *Envelope) exchange(ctx context.Context, method Method, params json.RawMessage, end func(), elapsed *time.Duration) (json.RawMessage, error) {
	link.mu.Lock()
	link.next++
	id := link.next
	request := &exchange{id: id, ctx: ctx, answer: make(chan frame, 1), written: make(chan struct{}), end: end}
	link.mu.Unlock()
	line, err := json.Marshal(frame{Version: "2.0", ID: id, Method: method, Params: params})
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
		if elapsed != nil {
			*elapsed = max(time.Nanosecond, request.received.Sub(request.sent))
		}
		return reply.Result, nil
	}
}

func (link *Envelope) write() {
	defer link.Close()
	for {
		select {
		case <-link.closed:
			return
		case request := <-link.queue:
			if request.answer == nil {
				if !link.writeReply(request.line) {
					return
				}
				continue
			}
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
		if json.Unmarshal(line, &reply) != nil || reply.Version != "2.0" {
			return
		}
		if reply.Method != "" {
			if link.host == nil || reply.Result != nil || reply.Error != nil || reply.Params == nil {
				return
			}
			select {
			case link.workers <- struct{}{}:
				go link.serve(reply)
			default:
				return
			}
			continue
		}
		if (reply.Result == nil) == (reply.Error == nil) {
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
		if request.end != nil {
			request.end()
		}
		request.answer <- reply
	}
}

func (link *Envelope) serve(request frame) {
	defer func() { <-link.workers }()
	ctx, cancel := context.WithTimeout(link.ctx, 30*time.Second)
	defer cancel()
	result, code := link.host(ctx, request.Method, request.Params, request.ID == 0)
	if request.ID == 0 {
		return
	}
	reply := frame{Version: "2.0", ID: request.ID, Result: result}
	if code != "" {
		reply.Result = nil
		reply.Error, _ = json.Marshal(map[string]any{"code": -32000, "message": code})
	}
	line, err := json.Marshal(reply)
	if err != nil || len(line) >= MaxLine {
		link.Close()
		return
	}
	select {
	case link.queue <- &exchange{line: append(line, '\n')}:
	default:
		link.Close()
	}
}

func (link *Envelope) writeReply(line []byte) bool {
	timer := time.AfterFunc(30*time.Second, link.Close)
	defer timer.Stop()
	written, err := link.conn.Write(line)
	return err == nil && written == len(line)
}
