package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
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
	token, kept := sharedToken(one, two, apppb.TokenLevel_TOKEN_LEVEL_CONTROL, networkScope())
	const input = `{ "command" : "pwd", "args": [] }`
	r := &apppb.Request{Id: "pending", SessionId: sidB, Kind: &apppb.Request_Permission{Permission: &apppb.Permission{Tool: "Bash", Input: input}}}
	if err := two.srv.Update(two.ctx, func(tx state.Tx) error { return putMessage(tx, requests, r.Id, r) }); err != nil {
		t.Fatal(err)
	}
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
