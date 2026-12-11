package mcp

import (
	"bytes"
	"encoding/json"
	"net/http"
)

// parseMessage reads one JSON-RPC message a client sent: a request, or a
// notification, with no id. What is not one is answered as JSON-RPC says:
// unreadable JSON as a parse error; a batch, a response, or a request
// whose jsonrpc is not "2.0", whose id is neither a string nor an integer,
// or whose method is not a string as an invalid request; params that are
// not an object as invalid params. A refusal names the id, if it could be
// read.
func parseMessage(b []byte) (message, *answer) {
	refuse := func(code int, msg string, id json.RawMessage) (message, *answer) {
		a := failed(http.StatusBadRequest, code, msg, nil)
		a.res.ID = id
		return message{}, &a
	}
	if t := bytes.TrimSpace(b); len(t) > 0 && t[0] == '[' {
		return refuse(codeInvalidRequest, "one message at a time", nil)
	}
	var raw map[string]json.RawMessage
	if json.Unmarshal(b, &raw) != nil || raw == nil {
		return refuse(codeParse, "parse error", nil)
	}
	id, hasID := raw["id"]
	if hasID && !validID(id) {
		return refuse(codeInvalidRequest, "a request's id is a string or an integer", nil)
	}
	var version, method string
	if json.Unmarshal(raw["jsonrpc"], &version) != nil || version != "2.0" {
		return refuse(codeInvalidRequest, `jsonrpc must be "2.0"`, id)
	}
	if json.Unmarshal(raw["method"], &method) != nil || method == "" {
		return refuse(codeInvalidRequest, "a request names its method", id)
	}
	params, hasParams := raw["params"]
	if hasParams && (len(bytes.TrimSpace(params)) == 0 || bytes.TrimSpace(params)[0] != '{') {
		return refuse(codeInvalidParams, "params is an object", id)
	}
	return message{JSONRPC: version, ID: id, Method: method, Params: params}, nil
}

// validID says whether id is a JSON string or integer: MCP allows no null,
// and an id of a fraction would not be matched.
func validID(id json.RawMessage) bool {
	id = bytes.TrimSpace(id)
	if len(id) == 0 {
		return false
	}
	if id[0] == '"' {
		var s string
		return json.Unmarshal(id, &s) == nil
	}
	var n json.Number
	if json.Unmarshal(id, &n) != nil {
		return false
	}
	_, err := n.Int64()
	return err == nil
}
