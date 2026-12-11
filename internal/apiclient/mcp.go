package apiclient

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"
)

const (
	// maxMCPLine bounds one message read from the MCP client.
	maxMCPLine = 4 << 20
	// maxMCPCalls bounds the calls under way at once.
	maxMCPCalls = 8
)

// Tool is one of the token's methods as an MCP tool: named as a session's
// agent knows it, "." become "_", with the method's request as its input.
type Tool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"inputSchema"`
	method      string
}

// notTools are methods the token may call that are no tools: the
// catalogue answers the whole API's descriptors, for writing a client,
// far more than a model's context holds.
var notTools = map[string]bool{"api.catalogue": true}

// Tools are the methods the token may call, from the Node's OpenAPI
// document, which lists only those, but for notTools.
func (c *Client) Tools(ctx context.Context) ([]Tool, error) {
	doc, err := c.OpenAPI(ctx)
	if err != nil {
		return nil, err
	}
	var d struct {
		Paths map[string]map[string]struct {
			OperationID string `json:"operationId"`
			Description string `json:"description"`
			RequestBody struct {
				Content map[string]struct {
					Schema json.RawMessage `json:"schema"`
				} `json:"content"`
			} `json:"requestBody"`
		} `json:"paths"`
	}
	if err := json.Unmarshal(doc, &d); err != nil {
		return nil, err
	}
	var tools []Tool
	for path, ops := range d.Paths {
		op, ok := ops["post"]
		method, isMethod := strings.CutPrefix(path, "/api/")
		if !ok || !isMethod || notTools[method] {
			continue
		}
		tools = append(tools, Tool{Name: op.OperationID, Description: op.Description,
			InputSchema: op.RequestBody.Content["application/json"].Schema, method: method})
	}
	return tools, nil
}

type rpcMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// ServeMCP serves the Model Context Protocol over in and out, one JSON
// message a line, as an MCP client starts a stdio server: its tools are
// the token's methods, each call one call of the API.
func (c *Client) ServeMCP(ctx context.Context, in io.Reader, out io.Writer) error {
	tools, err := c.Tools(ctx)
	if err != nil {
		return err
	}
	byName := map[string]Tool{}
	for _, t := range tools {
		byName[t.Name] = t
	}
	var writes sync.Mutex
	write := func(m rpcMessage) {
		m.JSONRPC = "2.0"
		b, _ := json.Marshal(m)
		writes.Lock()
		defer writes.Unlock()
		_, _ = out.Write(append(b, '\n'))
	}
	slots := make(chan struct{}, maxMCPCalls)
	var calls sync.WaitGroup
	defer calls.Wait()
	scan := bufio.NewScanner(in)
	scan.Buffer(make([]byte, 4096), maxMCPLine)
	for scan.Scan() {
		var m rpcMessage
		if json.Unmarshal(scan.Bytes(), &m) != nil {
			write(rpcMessage{ID: json.RawMessage("null"), Error: &rpcError{-32700, "parse error"}})
			continue
		}
		if len(m.ID) == 0 {
			continue // a notification
		}
		switch m.Method {
		case "initialize":
			write(rpcMessage{ID: m.ID, Result: map[string]any{
				"protocolVersion": "2024-11-05",
				"capabilities":    map[string]any{"tools": map[string]any{}},
				"serverInfo":      map[string]string{"name": "vandra", "version": "1"},
			}})
		case "ping":
			write(rpcMessage{ID: m.ID, Result: map[string]any{}})
		case "tools/list":
			write(rpcMessage{ID: m.ID, Result: map[string]any{"tools": tools}})
		case "tools/call":
			select {
			case slots <- struct{}{}:
			case <-ctx.Done():
				return ctx.Err()
			}
			calls.Add(1)
			go func() {
				defer calls.Done()
				defer func() { <-slots }()
				write(rpcMessage{ID: m.ID, Result: c.callTool(ctx, byName, m.Params)})
			}()
		default:
			write(rpcMessage{ID: m.ID, Error: &rpcError{-32601, "method not found"}})
		}
	}
	return scan.Err()
}

// callTool answers one tools/call: the method's answer as text, or what
// went wrong, marked an error, for the model to read.
func (c *Client) callTool(ctx context.Context, tools map[string]Tool, params json.RawMessage) map[string]any {
	var p struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	text, failed := "", true
	if err := json.Unmarshal(params, &p); err != nil {
		text = "invalid tool call"
	} else if t, ok := tools[p.Name]; !ok {
		text = "no tool " + p.Name + " for this token"
	} else if answer, err := c.Call(ctx, t.method, p.Arguments); err != nil {
		var e *Error
		if errors.As(err, &e) {
			text = e.Error()
		} else {
			text = "the Node could not be reached: " + err.Error()
		}
	} else {
		text, failed = string(answer), false
	}
	return map[string]any{"content": []any{map[string]string{"type": "text", "text": text}}, "isError": failed}
}
