package app

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/uri"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// request.list answers a token's caller what its scope reaches waits for
// it to answer, whole, as request.answer takes it: a permission with its
// options by id, questions with their ids and choices. Not what only a
// device answers (a secret, a session to start, the Node's own consent),
// nor one already answered, nor another project's; and only from READ up.
func TestRequestListShowsWhatATokenMayAnswer(t *testing.T) {
	f := newFixture(t)
	proj, in := f.tempProject()
	_, out := f.tempProject()
	allow := &apppb.Option{Id: "allow", Label: "Allow", Kind: apppb.OptionKind_OPTION_KIND_ALLOW_ONCE}
	ask := &apppb.Questions{Questions: []*apppb.Question{{Id: "0", Header: "Plan", Text: "Which plan?", Other: true,
		Choices: []*apppb.Choice{{Label: "A", Description: "fast"}, {Label: "B", Description: "safe"}}}}}
	reqs := map[string]*apppb.Request{
		"permission":   {SessionId: in, CreatedMs: 1, Kind: &apppb.Request_Permission{Permission: &apppb.Permission{Tool: "Bash", Title: "make test", Detail: "to check", Input: `{"command":"make test"}`, Options: []*apppb.Option{allow}}}},
		"truncated":    {SessionId: in, CreatedMs: 8, Kind: &apppb.Request_Permission{Permission: &apppb.Permission{Tool: "Bash", InputTruncated: true}}},
		"questions":    {SessionId: in, CreatedMs: 2, Kind: &apppb.Request_Questions{Questions: ask}},
		"answered":     {SessionId: in, CreatedMs: 3, Answer: &apppb.Answer{OptionId: "allow"}, Kind: &apppb.Request_Permission{Permission: &apppb.Permission{Options: []*apppb.Option{allow}}}},
		"node consent": {SessionId: in, CreatedMs: 4, Kind: &apppb.Request_Permission{Permission: &apppb.Permission{Node: true, Options: []*apppb.Option{allow}}}},
		"secret":       {SessionId: in, CreatedMs: 5, Kind: &apppb.Request_Secret{Secret: &apppb.SecretRequest{Label: "CI token"}}},
		"start":        {SessionId: in, CreatedMs: 6, Kind: &apppb.Request_Start{Start: &apppb.StartRequest{}}},
		"other":        {SessionId: out, CreatedMs: 7, Kind: &apppb.Request_Questions{Questions: ask}},
	}
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		for id, r := range reqs {
			r.Id = id
			if err := putMessage(tx, requests, id, r); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	projectScope := &apppb.TokenScope{Kind: &apppb.TokenScope_Project{Project: &apppb.TokenProject{Dir: proj}}}
	list := func(token string) []map[string]any {
		t.Helper()
		code, got := f.api(loopback, token, "request.list", "{}")
		if code != http.StatusOK {
			t.Fatalf("request.list: %d %v", code, got)
		}
		b, _ := json.Marshal(got["requests"])
		var rows []map[string]any
		_ = json.Unmarshal(b, &rows)
		return rows
	}
	for _, level := range []apppb.TokenLevel{apppb.TokenLevel_TOKEN_LEVEL_READ, apppb.TokenLevel_TOKEN_LEVEL_MESSAGE} {
		token, _ := f.newToken(level, projectScope, time.Hour)
		rows := list(token)
		if len(rows) != 3 {
			t.Fatalf("%v listed %d requests", level, len(rows))
		}
		for _, row := range rows {
			if p, ok := row["permission"].(map[string]any); ok {
				_, input := p["input"]
				_, flag := p["inputTruncated"]
				if input || flag {
					t.Fatalf("%v exposed permission input fields", level)
				}
			}
		}
	}
	control, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_CONTROL, projectScope, time.Hour)
	rows := list(control)
	var ids []string
	for _, r := range rows {
		ids = append(ids, r["id"].(string))
	}
	if !slices.Equal(ids, []string{"permission", "questions", "truncated"}) {
		t.Fatalf("listed %q, want the permissions and the questions of its project", ids)
	}
	p := rows[0]["permission"].(map[string]any)
	if p["tool"] != "Bash" || p["title"] != "make test" || p["detail"] != "to check" ||
		p["input"] != reqs["permission"].GetPermission().GetInput() || p["inputTruncated"] != false ||
		rows[0]["session"] != f.app.sessionURI(in) || rows[0]["node"] != f.app.nodeURI() {
		t.Fatalf("permission listed as %v", rows[0])
	}
	if tr := rows[2]["permission"].(map[string]any); tr["input"] != "" || tr["inputTruncated"] != true {
		t.Fatalf("truncated permission listed as %v", tr)
	}
	if o := p["options"].([]any)[0].(map[string]any); o["id"] != "allow" || o["label"] != "Allow" {
		t.Fatalf("option listed as %v", o)
	}
	q := rows[1]["questions"].(map[string]any)["questions"].([]any)[0].(map[string]any)
	if q["id"] != "0" || q["header"] != "Plan" || q["text"] != "Which plan?" || q["other"] != true || len(q["choices"].([]any)) != 2 {
		t.Fatalf("question listed as %v", q)
	}
	if c := q["choices"].([]any)[1].(map[string]any); c["label"] != "B" || c["description"] != "safe" {
		t.Fatalf("choice listed as %v", c)
	}

	// A session's token lists its session's alone; another's, none.
	mine, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_READ, &apppb.TokenScope{Kind: &apppb.TokenScope_Session{Session: out}}, time.Hour)
	if rows := list(mine); len(rows) != 1 || rows[0]["id"] != "other" {
		t.Fatalf("a session's token listed %v", rows)
	}
	// Without a live token it is refused.
	revoked, kept := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_READ, networkScope(), time.Hour)
	f.must("token.revoke", &apppb.RevokeToken{Id: kept.GetId()})
	for label, token := range map[string]string{"no token": "", "revoked": revoked} {
		if code, got := f.api(loopback, token, "request.list", "{}"); code != http.StatusUnauthorized {
			t.Errorf("%s: %d %v", label, code, got)
		}
	}
	if code, got := f.api(loopback, control, "request.list", `{"session":"`+in+`"}`); code != http.StatusBadRequest {
		t.Errorf("a field it does not take: %d %v", code, got)
	}
}

// A network token sees the same permission at either Node, but the raw
// arguments must never leave the Node holding the request.
func TestRequestListKeepsInputOnTheReceivingNode(t *testing.T) {
	one, two, _, _ := newNodeFixtures(t)
	const input = `{ "command" : "pwd", "args": [] }`
	r := &apppb.Request{Id: "pending", SessionId: sidB, Kind: &apppb.Request_Permission{Permission: &apppb.Permission{Tool: "Bash", Input: input}}}
	if err := two.srv.Update(two.ctx, func(tx state.Tx) error { return putMessage(tx, requests, r.Id, r) }); err != nil {
		t.Fatal(err)
	}
	control, controlKept := sharedToken(one, two, apppb.TokenLevel_TOKEN_LEVEL_CONTROL, networkScope())
	observer, observerKept := one.makeToken(&apppb.CreateToken{Scope: networkScope(), Level: apppb.TokenLevel_TOKEN_LEVEL_READ,
		RequestInput: true, ExpiresMs: time.Now().Add(time.Hour).UnixMilli()})
	two.eventually("two holds the observer", func() bool { _, ok := two.app.liveToken(two.ctx, observer); return ok })
	for token, kept := range map[string]*apppb.Token{control: controlKept, observer: observerKept} {
		keepsInputOnTheReceivingNode(t, one, two, token, kept, input)
	}
	// Only the Node that answered with input records that it did.
	for _, c := range one.tokenCalls() {
		if c.GetRequestInput() {
			t.Fatalf("the asking Node recorded input it never received: %v", c)
		}
	}
}

func keepsInputOnTheReceivingNode(t *testing.T, one, two *fixture, token string, kept *apppb.Token, input string) {
	t.Helper()
	for _, f := range []*fixture{two, one} {
		for transport, raw := range requestListJSON(t, f, token) {
			var result struct {
				Requests []struct{ Permission map[string]any }
			}
			if json.Unmarshal([]byte(raw), &result) != nil || len(result.Requests) != 1 || result.Requests[0].Permission["tool"] != "Bash" {
				t.Fatalf("%s request.list: %s", transport, raw)
			}
			p := result.Requests[0].Permission
			if _, old := p["input_truncated"]; old {
				t.Fatalf("%s: unexpected snake case key: %s", transport, raw)
			}
			if f == two {
				if p["input"] != input || p["inputTruncated"] != false {
					t.Fatalf("%s local permission: %s", transport, raw)
				}
			} else {
				_, hasInput := p["input"]
				_, hasFlag := p["inputTruncated"]
				if hasInput || hasFlag {
					t.Fatalf("%s remote permission: %s", transport, raw)
				}
			}
		}
	}

	// Check the forwarded reply before the receiving Node filters it.
	_, remote := two.app.self()
	m, _ := tokenMethod(requestListQuery)
	wire, err := one.app.tokenCallAt(one.ctx, remote, kept, m, [16]byte{}, nil, false)
	var list apppb.ListedRequests
	if err != nil || proto.Unmarshal(wire, &list) != nil || len(list.Requests) != 1 {
		t.Fatalf("forwarded request.list: %v, %v", err, &list)
	}
	p := list.Requests[0].GetPermission()
	if p == nil || p.Input != nil || p.InputTruncated != nil {
		t.Fatalf("forwarded permission: %v", p)
	}

	// A remote reply cannot opt in by claiming the local Node URI.
	list.Requests[0].Node = one.app.nodeURI()
	p.Input, p.InputTruncated = proto.String(input), proto.Bool(false)
	wire, err = proto.Marshal(&list)
	if err != nil {
		t.Fatal(err)
	}
	merged := one.app.mergeRequests([]fanAnswer{{node: remote, answer: wire}}, nil)
	if p := merged.Requests[0].GetPermission(); p.Input != nil || p.InputTruncated != nil {
		t.Fatalf("merged remote permission: %v", p)
	}
}

// Keep the original JSON bytes, unwrapping only the MCP transport envelope.
func requestListJSON(t *testing.T, f *fixture, token string) map[string]string {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, "/api/request.list", strings.NewReader("{}"))
	r.RemoteAddr = loopback
	r.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	f.app.APIHandler().ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("request.list: %d %s", w.Code, w.Body)
	}
	m := f.mcp(loopback, token, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"request_list","arguments":{}}}`)
	var reply struct {
		Result struct {
			IsError bool
			Content []struct{ Text string }
		}
	}
	if m.Code != http.StatusOK || json.Unmarshal(m.Body.Bytes(), &reply) != nil || reply.Result.IsError || len(reply.Result.Content) != 1 {
		t.Fatalf("request_list: %d %s", m.Code, m.Body)
	}
	return map[string]string{"HTTP": w.Body.String(), "MCP": reply.Result.Content[0].Text}
}

// A READ token made with requestInput reads, at the Node holding them, the
// raw input of the permissions its scope reaches, and nothing more: a
// session's token not its project's other sessions', a project's not
// another project's. It is refused all a READ token is, is the only kind
// of token below CONTROL that may be made so, and ends at once when
// revoked. Each read is recorded, never the input.
func TestRequestInputIsAReadTokensOnlyExtra(t *testing.T) {
	f := newFixture(t)
	proj, first := f.tempProject()
	second := uri.NewID().String()
	f.must("session.create", &apppb.CreateSession{Id: second, Cwd: proj, Agent: "gate"})
	_, far := f.tempProject()
	allow := &apppb.Option{Id: "allow", Label: "Allow", Kind: apppb.OptionKind_OPTION_KIND_ALLOW_ONCE}
	held := map[string]*apppb.Permission{
		"one": {Input: `{"command":"echo synthetic-secret-one"}`},
		"two": {Input: `{"command":"echo synthetic-secret-two"}`},
		"cut": {InputTruncated: true},
		"far": {Input: `{"command":"echo synthetic-secret-far"}`},
	}
	sessionOf := map[string]string{"one": first, "two": second, "cut": second, "far": far}
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		for id, p := range held {
			p.Tool, p.Options = "Bash", []*apppb.Option{allow}
			r := &apppb.Request{Id: id, SessionId: sessionOf[id], CreatedMs: 1, Kind: &apppb.Request_Permission{Permission: p}}
			if err := putMessage(tx, requests, id, r); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(time.Hour).UnixMilli()
	sessionScope := &apppb.TokenScope{Kind: &apppb.TokenScope_Session{Session: first}}
	projectScope := &apppb.TokenScope{Kind: &apppb.TokenScope_Project{Project: &apppb.TokenProject{Dir: proj}}}
	for _, level := range []apppb.TokenLevel{apppb.TokenLevel_TOKEN_LEVEL_MESSAGE, apppb.TokenLevel_TOKEN_LEVEL_CONTROL, apppb.TokenLevel_TOKEN_LEVEL_MANAGE} {
		f.reject("invalid", "token.create", &apppb.CreateToken{Id: "00000000000000aa", Hash: make([]byte, 32), Name: "x",
			Scope: sessionScope, Level: level, RequestInput: true, ExpiresMs: later})
	}
	// inputs is each listed request's input and inputTruncated, or "-"
	// for one listed without them.
	inputs := func(token string) map[string]string {
		t.Helper()
		code, got := f.api(loopback, token, "request.list", "{}")
		if code != http.StatusOK {
			t.Fatalf("request.list: %d %v", code, got)
		}
		seen := map[string]string{}
		for _, r := range got["requests"].([]any) {
			row := r.(map[string]any)
			p := row["permission"].(map[string]any)
			in, hasIn := p["input"]
			cut, hasCut := p["inputTruncated"]
			seen[row["id"].(string)] = "-"
			if hasIn || hasCut {
				seen[row["id"].(string)] = fmt.Sprintf("%v|%v", in, cut)
			}
		}
		return seen
	}
	want := func(ids ...string) map[string]string {
		out := map[string]string{}
		for _, id := range ids {
			out[id] = fmt.Sprintf("%s|%v", held[id].GetInput(), held[id].GetInputTruncated())
		}
		return out
	}
	hidden := map[string]string{"one": "-", "two": "-", "cut": "-", "far": "-"}
	plain, plainKept := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_READ, networkScope(), time.Hour)
	if got := inputs(plain); !maps.Equal(got, hidden) {
		t.Fatalf("a plain READ token read %v", got)
	}
	observer, observerKept := f.makeToken(&apppb.CreateToken{Scope: sessionScope, Level: apppb.TokenLevel_TOKEN_LEVEL_READ, RequestInput: true, ExpiresMs: later})
	if got := inputs(observer); !maps.Equal(got, want("one")) {
		t.Fatalf("a session's observer read %v, want its session's alone", got)
	}
	project, _ := f.makeToken(&apppb.CreateToken{Scope: projectScope, Level: apppb.TokenLevel_TOKEN_LEVEL_READ, RequestInput: true, ExpiresMs: later})
	if got := inputs(project); !maps.Equal(got, want("one", "two", "cut")) {
		t.Fatalf("a project's observer read %v, want its project's alone", got)
	}
	wide, _ := f.makeToken(&apppb.CreateToken{Scope: networkScope(), Level: apppb.TokenLevel_TOKEN_LEVEL_READ, RequestInput: true, ExpiresMs: later})
	if got := inputs(wide); !maps.Equal(got, want("one", "two", "cut", "far")) {
		t.Fatalf("a Network's observer read %v", got)
	}
	if code, got := f.api(loopback, observer, "token.self", "{}"); code != http.StatusOK || got["requestInput"] != true || got["level"] != "TOKEN_LEVEL_READ" {
		t.Fatalf("token.self: %d %v", code, got)
	}
	for _, c := range []struct{ method, body string }{
		{"request.answer", `{"requestId":"one","optionId":"allow"}`},
		{"session.send", `{"session":"` + first + `","text":"hi"}`},
		{"session.archive", `{"session":"` + first + `"}`},
	} {
		if code, got := f.api(loopback, observer, c.method, c.body); code != http.StatusForbidden {
			t.Errorf("%s: %d %v", c.method, code, got)
		}
	}
	if got := inputs(observer); !maps.Equal(got, want("one")) {
		t.Fatalf("after refused writes the observer read %v", got)
	}
	read := map[string]int{}
	for _, c := range f.tokenCalls() {
		b, _ := proto.Marshal(c)
		if strings.Contains(string(b), "synthetic-secret") {
			t.Fatal("a token call's record holds the input")
		}
		if c.GetMethod() == requestListQuery && c.GetRequestInput() {
			read[c.GetToken()]++
		}
	}
	if read[observerKept.GetId()] != 2 || read[plainKept.GetId()] != 0 {
		t.Fatalf("recorded input reads %v", read)
	}

	// A MESSAGE token holding the flag, as no Node keeps one, reads none.
	var raw [tokenBytes]byte
	_, _ = rand.Read(raw[:])
	slipped := formatToken(raw)
	h := tokenHash(slipped)
	forged := proto.CloneOf(observerKept)
	forged.Id, forged.Level, forged.Scope = hex.EncodeToString(raw[:tokenIDBytes]), apppb.TokenLevel_TOKEN_LEVEL_MESSAGE, networkScope()
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		if err := tx.Put(tokenHashes, forged.GetId(), h[:]); err != nil {
			return err
		}
		return putMessage(tx, tokens, forged.GetId(), forged)
	}); err != nil {
		t.Fatal(err)
	}
	if got := inputs(slipped); !maps.Equal(got, hidden) {
		t.Fatalf("a MESSAGE token with the flag read %v", got)
	}

	// Revoked, the observer's very next call is refused, with no input.
	f.must("token.revoke", &apppb.RevokeToken{Id: observerKept.GetId()})
	if code, got := f.api(loopback, observer, "request.list", "{}"); code != http.StatusUnauthorized || got["requests"] != nil {
		t.Fatalf("a revoked observer: %d %v", code, got)
	}
}

// An observer revoked at one Node is refused there at once; the Node
// holding the request refuses it as soon as it hears of the revocation,
// told at once when reachable. Until then it is still the token it was.
func TestARevokedObserverReadsNoInputAtEitherNode(t *testing.T) {
	one, two, _, _ := newNodeFixtures(t)
	const input = `{"command":"echo synthetic-secret"}`
	r := &apppb.Request{Id: "pending", SessionId: sidB, Kind: &apppb.Request_Permission{Permission: &apppb.Permission{Tool: "Bash", Input: input}}}
	if err := two.srv.Update(two.ctx, func(tx state.Tx) error { return putMessage(tx, requests, r.Id, r) }); err != nil {
		t.Fatal(err)
	}
	observer, kept := one.makeToken(&apppb.CreateToken{Scope: networkScope(), Level: apppb.TokenLevel_TOKEN_LEVEL_READ,
		RequestInput: true, ExpiresMs: time.Now().Add(time.Hour).UnixMilli()})
	two.eventually("two holds the observer", func() bool { _, ok := two.app.liveToken(two.ctx, observer); return ok })
	if code, got := two.api(loopback, observer, "request.list", "{}"); code != http.StatusOK ||
		got["requests"].([]any)[0].(map[string]any)["permission"].(map[string]any)["input"] != input {
		t.Fatalf("before revocation, at the holding Node: %d %v", code, got)
	}
	one.must("token.revoke", &apppb.RevokeToken{Id: kept.GetId()})
	if code, got := one.api(loopback, observer, "request.list", "{}"); code != http.StatusUnauthorized || got["requests"] != nil {
		t.Fatalf("at the revoking Node, at once: %d %v", code, got)
	}
	two.eventually("two refuses the revoked observer", func() bool {
		code, _ := two.api(loopback, observer, "request.list", "{}")
		return code == http.StatusUnauthorized
	})
}
