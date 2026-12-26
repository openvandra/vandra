package provideregress

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"time"

	"github.com/openvandra/vandra/internal/app/internal/broker"
	"github.com/openvandra/vandra/internal/provider"
)

type message struct {
	Version string          `json:"jsonrpc"`
	ID      uint64          `json:"id"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   json.RawMessage `json:"error,omitempty"`
}

func (host *Host) Inproc(kind string, lookup provider.Lookup) (*Process, error) {
	plugin, err := provider.New(kind, lookup)
	if err != nil {
		return nil, err
	}
	client, server := net.Pipe()
	go servePlugin(server, plugin)
	return host.Connect(client), nil
}

type rpc struct {
	conn   net.Conn
	id     uint64
	token  string
	answer chan message
}

func (call *rpc) write(frame message) error {
	frame.ID = call.id
	frame.Version = "2.0"
	line, err := json.Marshal(frame)
	if err != nil || len(line) >= broker.MaxLine {
		return broker.ErrInvalid
	}
	_, err = call.conn.Write(append(line, '\n'))
	return err
}

func (call *rpc) Fetch(ctx context.Context, template string) ([]string, error) {
	params, _ := json.Marshal(fetchRequest{Context: call.token, Template: template, Vars: map[string]string{}})
	if err := call.write(message{Method: "host/egress.fetch", Params: params}); err != nil {
		return nil, err
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case reply := <-call.answer:
		var result FetchResult
		var ids []string
		if reply.Error != nil || json.Unmarshal(reply.Result, &result) != nil || result.Status < 200 || result.Status >= 300 || json.Unmarshal(result.Projection, &ids) != nil {
			return nil, ErrResponse
		}
		return ids, nil
	}
}

func (call *rpc) run(parent context.Context, plugin *provider.Plugin, request message, finished chan<- uint64) {
	var reply message
	defer func() {
		if recover() != nil || reply.Result == nil || !json.Valid(reply.Result) {
			reply = message{Error: json.RawMessage(`{"code":-32000,"message":"bad_response"}`)}
		}
		// The broker can replace this call as soon as it reads the reply.
		select {
		case finished <- call.id:
		case <-parent.Done():
			return
		}
		if call.write(reply) != nil {
			_ = call.conn.Close()
		}
	}()
	ctx, cancel := context.WithTimeout(parent, 30*time.Second)
	defer cancel()
	var scope struct {
		Context string `json:"context"`
	}
	if json.Unmarshal(request.Params, &scope) != nil {
		return
	}
	call.token = scope.Context
	result, err := plugin.Call(ctx, request.Method, request.Params, call)
	if err == nil {
		reply.Result = result
	}
}

func servePlugin(conn net.Conn, plugin *provider.Plugin) {
	defer func() { _ = conn.Close() }()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	reader := bufio.NewReaderSize(conn, broker.MaxLine)
	pending := map[uint64]*rpc{}
	finished := make(chan uint64, broker.Slots)
	for {
		line, err := reader.ReadSlice('\n')
		var frame message
		if err != nil || json.Unmarshal(line, &frame) != nil || frame.Version != "2.0" {
			return
		}
		for len(finished) > 0 {
			delete(pending, <-finished)
		}
		if frame.Method == "" {
			if call := pending[frame.ID]; call != nil {
				select {
				case call.answer <- frame:
				default:
					return
				}
			}
			continue
		}
		if len(pending) >= broker.Slots {
			return
		}
		call := &rpc{conn: conn, id: frame.ID, answer: make(chan message, 1)}
		pending[frame.ID] = call
		go call.run(ctx, plugin, frame, finished)
	}
}
