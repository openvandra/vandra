package claude

import (
	"context"
	"encoding/json"
	"slices"
	"time"

	"github.com/Bowl42/vandra/internal/app"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

// mcpWait bounds a call waiting for the turn making it to be served: past
// a cold reindex of a large transcript, which can take tens of seconds; a
// variable for tests.
var mcpWait = 2 * time.Minute

func (p *process) callMCP(requestID string, msg mcpMessage, line []byte) {
	p.mu.Lock()
	if p.mcp.turn == nil && (p.awake || p.sink != nil) && len(p.mcp.waiting) < maxMCPCalls {
		// Of a turn whose follower is to come, as one Claude Code began on
		// its own: it is answered once that serves.
		p.mcp.waiting = append(p.mcp.waiting, waitingCall{requestID: requestID, msg: msg, line: line})
		p.mu.Unlock()
		_ = p.h.Pin(requestID, line)
		// A follower that never comes does not keep Claude Code waiting.
		time.AfterFunc(mcpWait, func() {
			p.mu.Lock()
			refused := p.withdrawWaitingLocked("no turn is running", func(w waitingCall) bool { return w.requestID == requestID })
			p.mu.Unlock()
			p.queueMCPResponses(refused)
		})
		return
	}
	r, ok := p.startMCPLocked(requestID, msg, line)
	p.mu.Unlock()
	if ok {
		p.queueMCPResponse(r)
	}
}

// startMCPLocked starts the call for the turn served, or returns its
// refusal. Called with p.mu held.
func (p *process) startMCPLocked(requestID string, msg mcpMessage, line []byte) (mcpResponse, bool) {
	t := p.mcp.turn
	if t != nil && t.answered[requestID] {
		return mcpResponse{}, false
	}
	if p.mcp.calls[requestID] != nil {
		return mcpResponse{}, false
	}
	var params struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
		Meta      struct {
			ToolUseID string `json:"claudecode/toolUseId"`
		} `json:"_meta"`
	}
	if err := json.Unmarshal(msg.Params, &params); t != nil && (err != nil || params.Name == "" || !mcpArguments(params.Arguments)) {
		return mcpResponse{requestID: requestID, turn: t, pin: line, reply: mcpReply{
			JSONRPC: "2.0", ID: msg.ID, Error: &mcpError{Code: -32602, Message: "Invalid params"},
		}}, true
	}
	var failure string
	switch {
	case t == nil:
		failure = "no turn is running"
	case len(p.mcp.calls) >= maxMCPCalls:
		failure = "too many tool calls under way"
	default:
		found := false
		for _, tool := range p.mcp.tools {
			found = found || tool.Name == params.Name
		}
		if !found {
			failure = "no tool " + params.Name
		}
	}
	if failure != "" {
		return refusal(requestID, msg, line, t, failure), true
	}
	ctx, cancel := context.WithCancel(app.WithCall(t.ctx, params.Meta.ToolUseID))
	p.mcp.calls[requestID] = &mcpCall{id: msg.ID, cancel: cancel}
	t.calls.Add(1)
	go func() {
		defer t.calls.Done()
		defer cancel()
		defer func() {
			p.mu.Lock()
			delete(p.mcp.calls, requestID)
			p.mu.Unlock()
		}()
		_ = p.h.Pin(requestID, line)
		var text string
		var images []*apppb.BridgeImage
		var err error
		if c, ok := t.out.(imageCaller); ok {
			text, images, err = c.callWithImages(ctx, mcpObject(params.Arguments))
		} else {
			text, err = t.out.Call(ctx, params.Name, mcpObject(params.Arguments))
		}
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		if err != nil {
			text = err.Error()
		}
		done := make(chan struct{})
		p.queueMCPResponse(mcpResponse{requestID: requestID, turn: t, done: done, reply: mcpReply{
			JSONRPC: "2.0", ID: msg.ID, Result: mcpResult(text, err != nil, images...),
		}})
		select {
		case <-done:
		case <-p.done:
		}
	}()
	return mcpResponse{}, false
}

func refusal(requestID string, msg mcpMessage, line []byte, t *mcpTurn, failure string) mcpResponse {
	return mcpResponse{requestID: requestID, turn: t, pin: line, reply: mcpReply{
		JSONRPC: "2.0", ID: msg.ID, Result: mcpResult(failure, true),
	}}
}

// refuseWaitingLocked refuses the calls waiting for a turn that no longer
// comes, returning the refusals to send. Called with p.mu held.
func (p *process) refuseWaitingLocked() []mcpResponse {
	if p.mcp.turn != nil || p.awake || p.sink != nil {
		return nil
	}
	return p.withdrawWaitingLocked("no turn is running", func(waitingCall) bool { return true })
}

// withdrawWaitingLocked refuses, saying why, the waiting calls that
// match, returning the refusals to send. Called with p.mu held.
func (p *process) withdrawWaitingLocked(why string, match func(waitingCall) bool) []mcpResponse {
	var refused []mcpResponse
	p.mcp.waiting = slices.DeleteFunc(p.mcp.waiting, func(w waitingCall) bool {
		if match(w) {
			refused = append(refused, refusal(w.requestID, w.msg, w.line, nil, why))
		}
		return match(w)
	})
	return refused
}

// imageCaller is an Output whose tools answer with images too, as the
// tools of a bridged turn's requester do.
type imageCaller interface {
	callWithImages(ctx context.Context, args json.RawMessage) (string, []*apppb.BridgeImage, error)
}
