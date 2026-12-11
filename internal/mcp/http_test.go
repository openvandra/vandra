package mcp

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
)

type countingBackend struct{ calls int }

func (b *countingBackend) Tools(context.Context) ([]Tool, error) {
	return []Tool{{Name: "session_read", Method: "session.read"}, {Name: "session_send", Method: "session.send"}}, nil
}

func (b *countingBackend) Call(context.Context, Tool, json.RawMessage) (json.RawMessage, error) {
	b.calls++
	return json.RawMessage(`{}`), nil
}

func modernCall(name string) []byte {
	return []byte(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"` + name + `","arguments":{},
		"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{}}}}`)
}

func headers(version, method, name string) http.Header {
	h := http.Header{}
	h.Set("MCP-Protocol-Version", version)
	h.Set("Mcp-Method", method)
	if name != "" {
		h.Set("Mcp-Name", name)
	}
	return h
}

func twice(h http.Header, name, value string) http.Header {
	h.Add(name, value)
	return h
}

// A request whose mirrored headers say other than its body is refused
// before any tool is called: something routing on the headers would
// otherwise see one call and the Node make another.
func TestHeadersThatDisagreeWithTheBodyCallNothing(t *testing.T) {
	cases := map[string]http.Header{
		"another tool named":  headers(Modern, "tools/call", "session_read"),
		"no name":             headers(Modern, "tools/call", ""),
		"another method":      headers(Modern, "tools/list", "session_send"),
		"an older version":    headers("2025-11-25", "tools/call", "session_send"),
		"no version":          {"Mcp-Method": {"tools/call"}, "Mcp-Name": {"session_send"}},
		"a bad base64 header": headers(Modern, "tools/call", "=?base64?!!?="),
		"two names":           twice(headers(Modern, "tools/call", "session_send"), "Mcp-Name", "session_read"),
		"two methods":         twice(headers(Modern, "tools/call", "session_send"), "Mcp-Method", "tools/list"),
		"two versions":        twice(headers(Modern, "tools/call", "session_send"), "MCP-Protocol-Version", "2025-11-25"),
	}
	for what, h := range cases {
		b := &countingBackend{}
		status, body := HandleHTTP(t.Context(), b, h, modernCall("session_send"))
		var res response
		_ = json.Unmarshal(body, &res)
		if status != http.StatusBadRequest || res.Error == nil || res.Error.Code != codeHeaderMismatch || b.calls != 0 {
			t.Errorf("%s: %d %s, %d calls", what, status, body, b.calls)
		}
	}
	b := &countingBackend{}
	if status, body := HandleHTTP(t.Context(), b, headers(Modern, "tools/call", "=?base64?c2Vzc2lvbl9zZW5k?="), modernCall("session_send")); status != http.StatusOK || b.calls != 1 {
		t.Fatalf("an agreeing call: %d %s", status, body)
	}
}

// A version not served is answered with those that are, so a client
// retries with one.
func TestAnUnservedVersionNamesTheServedOnes(t *testing.T) {
	b := &countingBackend{}
	status, body := HandleHTTP(t.Context(), b, headers("1900-01-01", "tools/list", ""), []byte(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	var res struct {
		Error struct {
			Code int `json:"code"`
			Data struct {
				Supported []string `json:"supported"`
			} `json:"data"`
		} `json:"error"`
	}
	if json.Unmarshal(body, &res) != nil || status != http.StatusBadRequest || res.Error.Code != codeUnsupported || len(res.Error.Data.Supported) == 0 {
		t.Fatalf("%d %s", status, body)
	}
}

// What is not a JSON-RPC request or notification is refused as JSON-RPC
// says, before any tool is looked at, and a refusal names the id when it
// could be read.
func TestMessagesOutsideJSONRPCAreRefused(t *testing.T) {
	for _, c := range []struct {
		label, body string
		code        int
		id          string
	}{
		{"not JSON", `{"jsonrpc":`, codeParse, ""},
		{"a batch", `[{"jsonrpc":"2.0","id":1,"method":"ping"}]`, codeInvalidRequest, ""},
		{"another jsonrpc", `{"jsonrpc":"1.0","id":1,"method":"ping"}`, codeInvalidRequest, "1"},
		{"no jsonrpc", `{"id":"a","method":"ping"}`, codeInvalidRequest, `"a"`},
		{"a null id", `{"jsonrpc":"2.0","id":null,"method":"ping"}`, codeInvalidRequest, ""},
		{"a fractional id", `{"jsonrpc":"2.0","id":1.5,"method":"ping"}`, codeInvalidRequest, ""},
		{"an object id", `{"jsonrpc":"2.0","id":{},"method":"ping"}`, codeInvalidRequest, ""},
		{"a method not a string", `{"jsonrpc":"2.0","id":2,"method":7}`, codeInvalidRequest, "2"},
		{"a response", `{"jsonrpc":"2.0","id":3,"result":{}}`, codeInvalidRequest, "3"},
		{"params not an object", `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":["session_send"]}`, codeInvalidParams, "4"},
	} {
		b := &countingBackend{}
		status, body := HandleHTTP(t.Context(), b, http.Header{}, []byte(c.body))
		var res response
		if json.Unmarshal(body, &res) != nil || status != http.StatusBadRequest || res.Error == nil || res.Error.Code != c.code || string(res.ID) != c.id || b.calls != 0 {
			t.Errorf("%s: %d %s", c.label, status, body)
		}
	}
	if status, body := HandleHTTP(t.Context(), &countingBackend{}, http.Header{}, []byte(`{"jsonrpc":"2.0","id":"x","method":"ping"}`)); status != http.StatusOK {
		t.Fatalf("a string id: %d %s", status, body)
	}
}
