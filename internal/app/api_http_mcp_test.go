package app

import (
	"crypto/tls"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app/internal/uri"
	"github.com/openvandra/vandra/internal/apppb"
)

// mcp posts body to /mcp as a caller at addr, with token and headers in
// pairs, and answers the response.
func (f *fixture) mcp(addr, token, body string, header ...string) *httptest.ResponseRecorder {
	f.t.Helper()
	r := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(body))
	r.RemoteAddr = addr
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	for i := 0; i+1 < len(header); i += 2 {
		r.Header.Set(header[i], header[i+1])
	}
	w := httptest.NewRecorder()
	f.app.APIHandler().ServeHTTP(w, r)
	return w
}

const listTools = `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`

// /mcp takes a token as /api does: over TLS or from this machine, proved
// and live; and no more than a bound of request.
func TestMCPRefusesWhatTheAPIRefuses(t *testing.T) {
	f := newFixture(t)
	token, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_READ, networkScope(), time.Hour)
	expired, kept := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_READ, networkScope(), time.Hour)
	f.expireAt(kept, time.Now().Add(-time.Second))
	for _, c := range []struct {
		label, addr, token, body string
		header                   []string
		status                   int
	}{
		{"no token", loopback, "", listTools, nil, 401},
		{"bad token", loopback, "vandra_nope", listTools, nil, 401},
		{"expired token", loopback, expired, listTools, nil, 401},
		{"plain HTTP from another machine", "192.168.1.20:5000", token, listTools, nil, 403},
		{"over a MiB", loopback, token, `{"jsonrpc":"2.0","id":1,"method":"ping","params":{"x":"` + strings.Repeat("x", maxAPIBody) + `"}}`, nil, 413},
		{"from this machine", loopback, token, listTools, nil, 200},
	} {
		if w := f.mcp(c.addr, c.token, c.body, c.header...); w.Code != c.status {
			t.Errorf("%s: %d %s, want %d", c.label, w.Code, w.Body, c.status)
		}
	}
	r := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(listTools))
	r.RemoteAddr, r.TLS = "192.168.1.20:5000", &tls.ConnectionState{}
	r.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	f.app.APIHandler().ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("over TLS from another machine: %d %s", w.Code, w.Body)
	}
}

// A token's tools are the methods its level reaches, and a call of one
// is authorized, made and recorded as the API's: one outside the token's
// scope is refused, as a tool error the model reads. No session is kept.
func TestMCPToolsAreTheTokensAndCallsAreTheAPIs(t *testing.T) {
	f := newFixture(t)
	proj, in := f.tempProject()
	_, out := f.tempProject()
	token, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_READ, &apppb.TokenScope{Kind: &apppb.TokenScope_Project{Project: &apppb.TokenProject{Dir: proj}}}, time.Hour)

	w := f.mcp(loopback, token, `{"jsonrpc":"2.0","id":0,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"protocolVersion":"2025-06-18"`) || w.Header().Get("Mcp-Session-Id") != "" {
		t.Fatalf("initialize: %d %s %v", w.Code, w.Body, w.Header())
	}
	var list struct {
		Result struct{ Tools []struct{ Name string } }
	}
	if err := json.Unmarshal(f.mcp(loopback, token, listTools).Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	listed := map[string]bool{}
	for _, tool := range list.Result.Tools {
		listed[tool.Name] = true
	}
	if !listed["process_list"] || listed["process_start"] || listed["process_stop"] {
		t.Fatalf("a READ token's process tools: %v", listed)
	}
	if !listed["session_read"] || listed["session_send"] || listed["session_create"] || listed["api_catalogue"] {
		t.Fatalf("a READ token's tools: %v", listed)
	}

	callRead := func(session string) (bool, string) {
		w := f.mcp(loopback, token, `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"session_read","arguments":{"session":"`+session+`"}}}`)
		var res struct {
			Result struct {
				IsError bool
				Content []struct{ Text string }
			}
		}
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &res) != nil || len(res.Result.Content) != 1 {
			t.Fatalf("tools/call: %d %s", w.Code, w.Body)
		}
		return res.Result.IsError, res.Result.Content[0].Text
	}
	if isError, text := callRead(in); isError {
		t.Fatalf("reading a session in scope: %s", text)
	}
	if isError, text := callRead(out); !isError || !strings.HasPrefix(text, "forbidden:") {
		t.Fatalf("reading a session out of scope: %v %s", isError, text)
	}
	calls := f.tokenCalls()
	if len(calls) != 2 || calls[0].GetOutcome() != "ok" || calls[1].GetOutcome() != "forbidden" ||
		calls[1].GetMethod() != "session.read" || calls[1].GetSession() != out {
		t.Fatalf("recorded: %v", calls)
	}
}

// A tool's schema is the API's for the token: what only devices or agents
// set is not in it, and a call that sets it anyway is refused as /api
// refuses it, while what a token may give, as parent and
// permission_revision, is offered.
func TestMCPToolSchemasKeepToWhatATokenSets(t *testing.T) {
	f := newFixture(t)
	_, in := f.tempProject()
	token, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_CONTROL, networkScope(), time.Hour)
	var list struct {
		Result struct {
			Tools []struct {
				Name        string
				InputSchema struct{ Properties map[string]any }
			}
		}
	}
	if err := json.Unmarshal(f.mcp(loopback, token, listTools).Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	props := map[string]map[string]any{}
	for _, tool := range list.Result.Tools {
		props[tool.Name] = tool.InputSchema.Properties
	}
	if props["session_send"]["sentId"] != nil || props["session_create"]["parent"] == nil || props["session_update"]["parent"] == nil || props["session_update"]["permissionRevision"] == nil ||
		props["session_create"]["node"] == nil {
		t.Fatalf("schemas: send %v, create %v, update %v", props["session_send"], props["session_create"], props["session_update"])
	}
	w := f.mcp(loopback, token, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"session_send","arguments":{"session":"`+in+`","text":"hi","sentId":"bbbbbbbbbbbbbbbbbbbbbbbbba"}}}`)
	if !strings.Contains(w.Body.String(), `"isError":true`) || !strings.Contains(w.Body.String(), "invalid: sentId is not a token") {
		t.Fatalf("a hidden field set: %s", w.Body)
	}
	if calls := f.tokenCalls(); len(calls) != 1 || calls[0].GetOutcome() != "invalid" {
		t.Fatalf("recorded: %v", calls)
	}
}

// The request bodies the API holds at once are bounded in bytes, whatever
// the calls under way: past the budget a request is refused as busy, to
// be tried again, and each call gives its body's bytes back when it ends.
func TestTheBodiesHeldAtOnceAreBounded(t *testing.T) {
	f := newFixture(t)
	token, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_READ, networkScope(), time.Hour)
	if !f.app.apiBodies.take(maxAPIBodies - 8) {
		t.Fatal("the budget was not free")
	}
	if code, out := f.api(loopback, token, "session.list", `{"limit":   1}`); code != http.StatusTooManyRequests || out["code"] != "busy" {
		t.Fatalf("/api past the budget: %d %v", code, out)
	}
	if w := f.mcp(loopback, token, listTools); w.Code != http.StatusTooManyRequests {
		t.Fatalf("/mcp past the budget: %d %s", w.Code, w.Body)
	}
	f.app.apiBodies.give(maxAPIBodies - 8)
	if code, out := f.api(loopback, token, "session.list", "{}"); code != http.StatusOK {
		t.Fatalf("/api within the budget: %d %v", code, out)
	}
	if w := f.mcp(loopback, token, listTools); w.Code != http.StatusOK {
		t.Fatalf("/mcp within the budget: %d %s", w.Code, w.Body)
	}
	f.mcp(loopback, token, `{"jsonrpc":"2.0","id":1,"method":"ping","params":{"x":"`+strings.Repeat("x", maxAPIBody)+`"}}`)
	if f.app.apiBodies.used != 0 {
		t.Fatalf("%d bytes still held after the calls ended", f.app.apiBodies.used)
	}
}

func TestProjectTokenParentMCP(t *testing.T) {
	f := newFixture(t)
	dir, id := f.tempProject()
	_, other := f.tempProject()
	scope := &apppb.TokenScope{Kind: &apppb.TokenScope_Project{Project: &apppb.TokenProject{Dir: dir}}}
	token, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_CONTROL, scope, time.Hour)
	call := func(parent string, deny bool) string {
		t.Helper()
		w := f.mcp(loopback, token, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"session_create","arguments":{"agent":"gate","cwd":"`+dir+`","prompt":"work","parent":"`+parent+`"}}}`)
		var res struct {
			Result struct {
				IsError bool
				Content []struct{ Text string }
			}
		}
		if json.Unmarshal(w.Body.Bytes(), &res) != nil || len(res.Result.Content) != 1 || res.Result.IsError != deny {
			t.Fatalf("create: %s", w.Body)
		}
		return res.Result.Content[0].Text
	}
	if msg := call(f.app.sessionURI(other), true); !strings.HasPrefix(msg, "forbidden:") {
		t.Fatal(msg)
	}
	net, _ := f.app.self()
	remote := uri.URI{Kind: uri.KindSession, Network: uri.Network(net), Node: uri.ID{9}, Session: uri.NewID()}.String()
	if msg := call(remote, true); !strings.HasPrefix(msg, "unsupported:") {
		t.Fatal(msg)
	}
	req := f.childRequest(id, dir)
	req.Parent = remote
	f.reject("unsupported", "session.create", req)
	for depth := 1; depth <= 5; depth++ {
		parent := f.app.sessionURI(id)
		msg := call(parent, false)
		var child struct{ Id string }
		if json.Unmarshal([]byte(msg), &child) != nil || child.Id == "" {
			t.Fatal(msg)
		}
		f.started("work")
		f.agent.release <- nil
		f.waitIdle(child.Id)
		id = child.Id
		if s := f.session(id); s.Parent != parent || int(s.Depth) != depth {
			t.Fatal(s)
		}
	}
}

func TestTokenMoveSession(t *testing.T) {
	f := newFixture(t)
	dir, id := f.tempProject()
	_, other := f.tempProject()
	child := f.childAtRest(id, dir)
	leaf := f.childAtRest(child, dir)
	token, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_CONTROL, &apppb.TokenScope{Kind: &apppb.TokenScope_Project{Project: &apppb.TokenProject{Dir: dir}}}, time.Hour)
	move := func(target, parent string, want int) {
		t.Helper()
		code, out := f.api(loopback, token, "session.update", `{"session":"`+target+`","parent":"`+parent+`"}`)
		if code != want {
			t.Fatalf("move: %d %v", code, out)
		}
	}
	move(child, f.app.sessionURI(other), 403)
	move(child, "", 200)
	if f.session(child).Parent != "" || f.session(leaf).Depth != 1 {
		t.Fatal("subtree was not detached")
	}
	move(child, f.app.sessionURI(id), 200)
	if f.session(child).Parent != f.app.sessionURI(id) || f.session(leaf).Depth != 2 {
		t.Fatal("subtree was not restored")
	}

	code, list := f.api(loopback, token, "session.list", "{}")
	if code != 200 {
		t.Fatal(list)
	}
	for _, item := range list["sessions"].([]any) {
		row := item.(map[string]any)
		if row["id"] == child && row["parent"] == f.app.sessionURI(id) {
			return
		}
	}
	t.Fatalf("missing parent in list: %v", list)
}

func TestTokenCannotTransferAnOutOfScopeDescendant(t *testing.T) {
	f := newFixture(t)
	dir, root := f.tempProject()
	outside, _ := f.tempProject()
	child := f.childAtRest(root, dir)
	leaf := f.childAtRest(child, outside)
	token, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_CONTROL, &apppb.TokenScope{Kind: &apppb.TokenScope_Project{Project: &apppb.TokenProject{Dir: dir}}}, time.Hour)
	code, got := f.api(loopback, token, "session.update", `{"session":"`+child+`","parent":""}`)
	if code != 403 || f.session(child).Parent != f.app.sessionURI(root) || f.session(leaf).Depth != 2 {
		t.Fatalf("unexpected transfer: %d %v", code, got)
	}
}

func TestMCPSessionListCursor(t *testing.T) {
	f := newFixture(t)
	token, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_CONTROL, networkScope(), time.Hour)
	_, older := f.tempProject()
	_, newer := f.tempProject()
	if f.session(older).GetCreatedMs() == f.session(newer).GetCreatedMs() && older < newer {
		older, newer = newer, older
	}
	page := func(args string) map[string]any {
		t.Helper()
		w := f.mcp(loopback, token, `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"session_list","arguments":`+args+`}}`)
		var res struct {
			Result struct{ Content []struct{ Text string } }
		}
		var out map[string]any
		if json.Unmarshal(w.Body.Bytes(), &res) != nil || len(res.Result.Content) != 1 || json.Unmarshal([]byte(res.Result.Content[0].Text), &out) != nil {
			t.Fatal(w.Body)
		}
		return out
	}
	first := page(`{"limit":1}`)
	cursor, ok := first["nextCursor"].(string)
	if !ok || len(first["sessions"].([]any)) != 1 || first["sessions"].([]any)[0].(map[string]any)["id"] != newer {
		t.Fatalf("first page: %v", first)
	}
	f.tempProject()
	if code, out := f.api(loopback, token, "session.update", `{"session":"`+older+`","title":"renamed"}`); code != 200 {
		t.Fatal(out)
	}
	other, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_READ, networkScope(), time.Hour)
	args := `{"limit":0,"cursor":"` + cursor + `"}`
	if code, _ := f.api(loopback, other, "session.list", args); code != 400 {
		t.Fatalf("another token resumed the listing: %d", code)
	}
	last := page(args)
	if last["nextCursor"] != nil || len(last["sessions"].([]any)) != 1 || last["sessions"].([]any)[0].(map[string]any)["id"] != older {
		t.Fatalf("last page: %v", last)
	}
}
