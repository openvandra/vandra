package claude

import (
	"context"
	"encoding/json"
	"errors"
	"sync"

	"github.com/openvandra/vandra/internal/app"
)

const maxMCPCalls = 16

// mcpServer is guarded by process.mu; tools and key stay fixed for its lifetime.
type mcpServer struct {
	tools      []app.Tool
	key        string
	serversKey string
	// engine marks a bridge engine's: its tools are a requester's own.
	engine bool
	turn   *mcpTurn
	calls  map[string]*mcpCall
	// waiting holds the calls made before the turn making them is served.
	waiting  []waitingCall
	replies  chan mcpResponse
	overflow sync.Once
	// listed is closed once Claude Code has listed the tools offered
	// since they last changed.
	listed chan struct{}
}

type mcpTurn struct {
	ctx      context.Context
	out      app.Output
	answered map[string]bool
	calls    sync.WaitGroup
}

type waitingCall struct {
	requestID string
	msg       mcpMessage
	line      []byte
}

type mcpCall struct {
	id     json.RawMessage
	cancel context.CancelFunc
}

type mcpResponse struct {
	requestID string
	reply     mcpReply
	turn      *mcpTurn
	done      chan struct{}
	pin       []byte
	// hook says it answers a hook, with nothing to add, and not an MCP
	// request.
	hook bool
}

// serve installs the turn before any of its frames can be read or replayed.
func (p *process) serve(ctx context.Context, out app.Output, answered map[string]bool) func() {
	ctx, cancel := context.WithCancel(ctx)
	t := &mcpTurn{ctx: ctx, out: out, answered: answered}
	p.mu.Lock()
	p.mcp.turn = t
	waiting := p.mcp.waiting
	p.mcp.waiting = nil
	var refused []mcpResponse
	for _, w := range waiting {
		if r, ok := p.startMCPLocked(w.requestID, w.msg, w.line); ok {
			refused = append(refused, r)
		}
	}
	p.mu.Unlock()
	p.queueMCPResponses(refused)
	return func() {
		p.mu.Lock()
		p.mcp.turn = nil
		cancel()
		p.mu.Unlock()
		t.calls.Wait()
	}
}

func (p *process) cancelMCPCalls() {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, c := range p.mcp.calls {
		c.cancel()
	}
}

// mcpFrame consumes MCP requests even when no turn listens. Cancellation
// frames still go to the listener to withdraw ordinary permission requests.
func (p *process) mcpFrame(f frame, line []byte) bool {
	if f.Type == "control_cancel_request" {
		p.mu.Lock()
		if c := p.mcp.calls[f.RequestID]; c != nil {
			c.cancel()
		}
		withdrawn := p.withdrawWaitingLocked(context.Canceled.Error(), func(w waitingCall) bool { return w.requestID == f.RequestID })
		p.mu.Unlock()
		p.queueMCPResponses(withdrawn)
		return false
	}
	if f.Type != "control_request" {
		return false
	}
	var req struct {
		Subtype string     `json:"subtype"`
		Server  string     `json:"server_name"`
		Message mcpMessage `json:"message"`
	}
	if json.Unmarshal(f.Request, &req) != nil || req.Subtype != "mcp_message" {
		return false
	}
	msg := req.Message
	if req.Server != "vandra" {
		p.queueMCPResponse(mcpResponse{requestID: f.RequestID, reply: mcpReply{
			JSONRPC: "2.0", ID: msg.ID, Error: &mcpError{Code: -32601, Message: "Method not found"},
		}})
		return true
	}
	if msg.Method == "tools/call" && len(msg.ID) != 0 {
		p.callMCP(f.RequestID, msg, line)
		return true
	}
	if msg.Method == "notifications/cancelled" {
		var params struct {
			RequestID json.RawMessage `json:"requestId"`
		}
		_ = json.Unmarshal(msg.Params, &params)
		p.mu.Lock()
		for _, c := range p.mcp.calls {
			if mcpID(c.id) == mcpID(params.RequestID) {
				c.cancel()
			}
		}
		withdrawn := p.withdrawWaitingLocked(context.Canceled.Error(), func(w waitingCall) bool { return mcpID(w.msg.ID) == mcpID(params.RequestID) })
		p.mu.Unlock()
		p.queueMCPResponses(withdrawn)
	}
	r := p.mcpHandshake(msg)
	if len(msg.ID) == 0 {
		r = mcpReply{JSONRPC: "2.0", Result: map[string]any{}}
	}
	p.queueMCPResponse(mcpResponse{requestID: f.RequestID, reply: r})
	return true
}

func (p *process) queueMCPResponses(rs []mcpResponse) {
	for _, r := range rs {
		p.queueMCPResponse(r)
	}
}

// A single writer and a bounded queue keep a CLI that stops reading from
// creating unbounded goroutines while the reader continues routing frames.
func (p *process) queueMCPResponse(r mcpResponse) {
	select {
	case <-p.done:
		if r.done != nil {
			close(r.done)
		}
	case p.mcp.replies <- r:
	default:
		if r.done != nil {
			close(r.done)
		}
		p.mcp.overflow.Do(func() { go p.kill() })
	}
}

func (p *process) writeMCPResponses() {
	for {
		select {
		case <-p.done:
			return
		case r := <-p.mcp.replies:
			if len(r.pin) != 0 {
				_ = p.h.Pin(r.requestID, r.pin)
			}
			if p.alive() && (r.turn == nil || !errors.Is(context.Cause(r.turn.ctx), app.ErrDetached)) {
				answer := map[string]any{}
				if !r.hook {
					answer["mcp_response"] = r.reply
				}
				_ = p.respond(r.requestID, answer)
			}
			if r.done != nil {
				close(r.done)
			}
		}
	}
}
