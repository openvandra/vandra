package acpagent

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/acp"
)

type mcpRequest struct {
	ID     json.RawMessage `json:"id,omitempty"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params,omitempty"`
}

func (m *mcpServer) request(ctx context.Context, req mcpRequest) (any, error) {
	switch req.Method {
	case "initialize":
		return map[string]any{"protocolVersion": "2024-11-05", "capabilities": map[string]any{"tools": map[string]any{"listChanged": true}}, "serverInfo": map[string]string{"name": "vandra", "version": "1"}}, nil
	case "ping":
		return map[string]any{}, nil
	case "tools/list":
		m.mu.Lock()
		defer m.mu.Unlock()
		tools := make([]any, 0, len(m.tools))
		for _, t := range m.tools {
			schema := t.Schema
			if len(schema) == 0 {
				schema = json.RawMessage(`{"type":"object"}`)
			}
			tools = append(tools, map[string]any{"name": t.Name, "description": t.Description, "inputSchema": schema})
		}
		return map[string]any{"tools": tools}, nil
	case "tools/call":
		return m.call(ctx, req.Params)
	default:
		return nil, errors.New("unknown method")
	}
}

func (m *mcpServer) call(ctx context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if json.Unmarshal(raw, &p) != nil || p.Name == "" {
		return nil, errors.New("invalid tool call")
	}
	if len(p.Arguments) == 0 {
		p.Arguments = json.RawMessage(`{}`)
	}
	var object map[string]json.RawMessage
	if json.Unmarshal(p.Arguments, &object) != nil || object == nil {
		return nil, errors.New("arguments must be an object")
	}
	var waitDeadline time.Time
	var t *mcpTurn
	for {
		m.mu.Lock()
		if m.detached {
			m.mu.Unlock()
			return nil, errMCPDetached
		}
		t = m.turn
		if t == nil && m.expecting {
			ready := m.turnReady
			m.mu.Unlock()
			if waitDeadline.IsZero() {
				waitDeadline = time.Now().Add(mcpWait)
			}
			rem := time.Until(waitDeadline)
			if rem <= 0 {
				return nil, errors.New("tool unavailable in this session's turn")
			}
			timer := time.NewTimer(rem)
			select {
			case <-ready:
				timer.Stop()
				continue
			case <-ctx.Done():
				timer.Stop()
				return nil, ctx.Err()
			case <-timer.C:
				return nil, errors.New("tool unavailable in this session's turn")
			}
		}
		found := false
		for _, tool := range m.tools {
			found = found || tool.Name == p.Name
		}
		if t == nil || t.ctx.Err() != nil || !found {
			detached := m.detached || (t != nil && errors.Is(context.Cause(t.ctx), app.ErrDetached))
			m.mu.Unlock()
			if detached {
				return nil, errMCPDetached
			}
			return nil, errors.New("tool unavailable in this session's turn")
		}
		t.calls.Add(1)
		m.mu.Unlock()
		break
	}
	defer t.calls.Done()
	callCtx, cancel := context.WithTimeout(t.ctx, mcpCallTimeout)
	defer cancel()
	stop := context.AfterFunc(ctx, cancel)
	defer stop()
	text, err := t.out.Call(callCtx, p.Name, p.Arguments)
	// Once dispatched to t.out.Call, never return errMCPDetached (HTTP 503):
	// side effects may already have occurred, so BridgeMCP must not replay the
	// call on reconnect. Preserve a known result if the call succeeded; else
	// report the uncertain outcome as a terminal tool error.
	if err != nil {
		if errors.Is(context.Cause(t.ctx), app.ErrDetached) {
			text = "tool call interrupted while plugin detached; execution outcome is uncertain and call was not retried"
		} else {
			if callCtx.Err() != nil {
				err = callCtx.Err()
			}
			text = err.Error()
		}
	}
	if len(text) > acp.MaxMessage/2 {
		text = "tool result too large"
		err = errors.New(text)
	}
	return map[string]any{"content": []any{map[string]string{"type": "text", "text": text}}, "isError": err != nil}, nil
}
