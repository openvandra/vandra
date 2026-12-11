package app

import (
	"encoding/json"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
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
	read, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_READ, projectScope, time.Hour)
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
	rows := list(read)
	var ids []string
	for _, r := range rows {
		ids = append(ids, r["id"].(string))
	}
	if !slices.Equal(ids, []string{"permission", "questions"}) {
		t.Fatalf("listed %q, want the permission and the questions of its project", ids)
	}
	p := rows[0]["permission"].(map[string]any)
	if p["tool"] != "Bash" || p["title"] != "make test" || p["detail"] != "to check" || p["input"] != nil ||
		rows[0]["session"] != f.app.sessionURI(in) || rows[0]["node"] != f.app.nodeURI() {
		t.Fatalf("permission listed as %v", rows[0])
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
	if code, got := f.api(loopback, read, "request.list", `{"session":"`+in+`"}`); code != http.StatusBadRequest {
		t.Errorf("a field it does not take: %d %v", code, got)
	}
}
