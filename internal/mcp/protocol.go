package mcp

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
)

// Modern is the protocol version served statelessly, each request
// carrying it in its _meta. The legacy versions open with initialize;
// no session is kept for them either.
const Modern = "2026-07-28"

var legacy = []string{"2025-11-25", "2025-06-18", "2025-03-26", "2024-11-05"}

// supported are the versions served, newest first.
var supported = append([]string{Modern}, legacy...)

// The _meta keys of a modern request.
const (
	metaVersion      = "io.modelcontextprotocol/protocolVersion"
	metaCapabilities = "io.modelcontextprotocol/clientCapabilities"
	metaServerInfo   = "io.modelcontextprotocol/serverInfo"
)

// JSON-RPC and MCP error codes.
const (
	codeParse          = -32700
	codeInvalidRequest = -32600
	codeNoMethod       = -32601
	codeInvalidParams  = -32602
	codeInternal       = -32603
	codeHeaderMismatch = -32020
	codeUnsupported    = -32022
)

var serverInfo = map[string]string{"name": "vandra", "version": "1"}

// Backend calls the tools.
type Backend interface {
	// Tools are the tools the caller may call.
	Tools(ctx context.Context) ([]Tool, error)
	// Call calls tool with args, a JSON object, and answers its answer,
	// JSON; an error's text is what the model reads of a failure.
	Call(ctx context.Context, tool Tool, args json.RawMessage) (json.RawMessage, error)
}

type message struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

type params struct {
	Name            string                     `json:"name"`
	Arguments       json.RawMessage            `json:"arguments"`
	ProtocolVersion string                     `json:"protocolVersion"`
	Meta            map[string]json.RawMessage `json:"-"`
}

// readParams reads a request's params: absent params read as none.
func readParams(raw json.RawMessage) (params, error) {
	var p struct {
		params
		Meta map[string]json.RawMessage `json:"_meta"`
	}
	if len(raw) == 0 || string(raw) == "null" {
		return params{}, nil
	}
	err := json.Unmarshal(raw, &p)
	p.params.Meta = p.Meta
	return p.params, err
}

// version is the modern version a request's _meta names, and whether it
// names one: a request without is a legacy one.
func (p params) version() (string, bool) {
	raw, ok := p.Meta[metaVersion]
	if !ok {
		return "", false
	}
	var v string
	_ = json.Unmarshal(raw, &v)
	return v, true
}

// answer is a response and the HTTP status it goes with.
type answer struct {
	status int
	res    response
}

func failed(status, code int, msg string, data any) answer {
	return answer{status, response{Error: &rpcError{code, msg, data}}}
}

func unsupported(requested string) answer {
	return failed(http.StatusBadRequest, codeUnsupported, "Unsupported protocol version",
		map[string]any{"supported": supported, "requested": requested})
}

// handle answers one request, m, whose id is set.
func handle(ctx context.Context, b Backend, m message) answer {
	a := dispatch(ctx, b, m)
	a.res.JSONRPC, a.res.ID = "2.0", m.ID
	return a
}

func dispatch(ctx context.Context, b Backend, m message) answer {
	p, err := readParams(m.Params)
	if err != nil {
		return failed(http.StatusBadRequest, codeInvalidParams, "invalid params", nil)
	}
	v, modern := p.version()
	if m.Method == "initialize" {
		return initialize(p)
	}
	if modern {
		if v != Modern {
			return unsupported(v)
		}
		if _, ok := p.Meta[metaCapabilities]; !ok {
			return failed(http.StatusBadRequest, codeInvalidParams, "_meta lacks "+metaCapabilities, nil)
		}
	} else if m.Method == "server/discover" {
		return failed(http.StatusBadRequest, codeInvalidParams, "_meta lacks "+metaVersion, nil)
	}
	var result map[string]any
	switch m.Method {
	case "server/discover":
		result = map[string]any{"supportedVersions": supported, "capabilities": map[string]any{"tools": map[string]any{}}}
	case "ping":
		result = map[string]any{}
	case "tools/list":
		tools, err := b.Tools(ctx)
		if err != nil {
			return failed(http.StatusInternalServerError, codeInternal, "the tools could not be listed: "+err.Error(), nil)
		}
		result = map[string]any{"tools": tools}
	case "tools/call":
		result = call(ctx, b, p)
	default:
		return failed(http.StatusNotFound, codeNoMethod, "method not found", nil)
	}
	if modern {
		result["resultType"] = "complete"
		result["_meta"] = map[string]any{metaServerInfo: serverInfo}
	}
	return answer{http.StatusOK, response{Result: result}}
}

// initialize answers a legacy client's opening: the version it asked
// for if served, else the newest legacy one.
func initialize(p params) answer {
	v := p.ProtocolVersion
	if !slices.Contains(legacy, v) {
		v = legacy[0]
	}
	return answer{http.StatusOK, response{Result: map[string]any{
		"protocolVersion": v,
		"capabilities":    map[string]any{"tools": map[string]any{}},
		"serverInfo":      serverInfo,
	}}}
}

// call answers one tools/call: the method's answer as text, or what went
// wrong, marked an error, for the model to read.
func call(ctx context.Context, b Backend, p params) map[string]any {
	text, isError := "", true
	tool, err := find(ctx, b, p.Name)
	switch {
	case err != nil:
		text = err.Error()
	case tool == nil:
		text = "no tool " + p.Name + " for this token"
	default:
		args := p.Arguments
		if len(args) == 0 || string(args) == "null" {
			args = json.RawMessage("{}")
		}
		if answer, err := b.Call(ctx, *tool, args); err != nil {
			text = err.Error()
		} else {
			text, isError = string(answer), false
		}
	}
	return map[string]any{"content": []any{map[string]string{"type": "text", "text": text}}, "isError": isError}
}

func find(ctx context.Context, b Backend, name string) (*Tool, error) {
	tools, err := b.Tools(ctx)
	if err != nil {
		return nil, err
	}
	for i := range tools {
		if tools[i].Name == name {
			return &tools[i], nil
		}
	}
	return nil, nil
}
