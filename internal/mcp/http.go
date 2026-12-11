package mcp

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
)

// SameOrigin says whether r is from no web page, or from the Node's own:
// a page of another origin, as a DNS rebinding attack sends, is refused.
func SameOrigin(r *http.Request) bool {
	o := r.Header.Get("Origin")
	if o == "" {
		return true
	}
	scheme := "http://"
	if r.TLS != nil {
		scheme = "https://"
	}
	return o == scheme+r.Host
}

// HandleHTTP answers body, the one JSON-RPC message of a POST to the MCP
// endpoint, with r's headers: its HTTP status and the JSON it answers,
// nothing for a notification. No session is kept, and no stream opened.
func HandleHTTP(ctx context.Context, b Backend, h http.Header, body []byte) (int, []byte) {
	a, notification := handleHTTP(ctx, b, h, body)
	if notification {
		return http.StatusAccepted, nil
	}
	a.res.JSONRPC = "2.0"
	out, _ := json.Marshal(a.res)
	return a.status, append(out, '\n')
}

func handleHTTP(ctx context.Context, b Backend, h http.Header, body []byte) (answer, bool) {
	if trimmed := bytes.TrimSpace(body); len(trimmed) > 0 && trimmed[0] == '[' {
		return failed(http.StatusBadRequest, codeInvalidRequest, "one message a request", nil), false
	}
	var m message
	if json.Unmarshal(body, &m) != nil {
		return failed(http.StatusBadRequest, codeParse, "parse error", nil), false
	}
	if m.Method == "" {
		return failed(http.StatusBadRequest, codeInvalidRequest, "not a request", nil), false
	}
	if len(m.ID) == 0 {
		return answer{}, true
	}
	if string(m.ID) == "null" {
		return failed(http.StatusBadRequest, codeInvalidRequest, "a request's id is not null", nil), false
	}
	p, err := readParams(m.Params)
	if err != nil {
		return failed(http.StatusBadRequest, codeInvalidParams, "invalid params", nil), false
	}
	if a, ok := checkHeaders(h, m, p); !ok {
		a.res.ID = m.ID
		return a, false
	}
	return handle(ctx, b, m), false
}

// checkHeaders checks the headers a request's body is mirrored in. One
// without MCP-Protocol-Version is of a client older than 2025-06-18.
func checkHeaders(h http.Header, m message, p params) (answer, bool) {
	hv := h.Get("MCP-Protocol-Version")
	bv, modern := p.version()
	switch {
	case hv == "" && modern:
		return mismatch("MCP-Protocol-Version is missing"), false
	case hv == "":
		return answer{}, true
	case !slices.Contains(supported, hv):
		return unsupported(hv), false
	case modern && hv != bv:
		return mismatch("MCP-Protocol-Version does not match the request's _meta"), false
	case hv != Modern:
		return answer{}, true
	case !modern && m.Method != "initialize":
		return failed(http.StatusBadRequest, codeInvalidParams, "_meta lacks "+metaVersion, nil), false
	}
	if hm := h.Get("Mcp-Method"); hm != m.Method {
		return mismatch("Mcp-Method does not match the request's method"), false
	}
	if m.Method == "tools/call" {
		name, ok := headerValue(h.Values("Mcp-Name"))
		if !ok || name != p.Name {
			return mismatch("Mcp-Name does not match the tool called"), false
		}
	}
	return answer{}, true
}

func mismatch(msg string) answer {
	return failed(http.StatusBadRequest, codeHeaderMismatch, "Header mismatch: "+msg, nil)
}

// headerValue is the one value of a mirrored header, decoded from the
// =?base64?…?= form if it is in it.
func headerValue(values []string) (string, bool) {
	if len(values) != 1 {
		return "", false
	}
	v := values[0]
	if enc, ok := strings.CutPrefix(v, "=?base64?"); ok {
		enc, ok = strings.CutSuffix(enc, "?=")
		if !ok {
			return "", false
		}
		dec, err := base64.StdEncoding.DecodeString(enc)
		return string(dec), err == nil
	}
	for _, c := range []byte(v) {
		if c < 0x20 && c != '\t' || c > 0x7e {
			return "", false
		}
	}
	return v, true
}
