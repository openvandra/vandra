package app

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/uri"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// sharedToken makes a token at one, and waits until two holds it.
func sharedToken(one, two *fixture, level apppb.TokenLevel, scope *apppb.TokenScope) (string, *apppb.Token) {
	token, kept := one.newToken(level, scope, time.Hour)
	two.eventually("two holds the token", func() bool { _, ok := two.app.liveToken(two.ctx, token); return ok })
	return token, kept
}

func (f *fixture) events(token, query string) (int, map[string]any) {
	f.t.Helper()
	r := httptest.NewRequest(http.MethodGet, "/api/events?limit=500"+query, nil)
	r.RemoteAddr = loopback
	r.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	f.app.APIHandler().ServeHTTP(w, r)
	var out map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out
}

// A token made at one Node works at the other: it acts on either's
// sessions, lists both, makes a session on the other, and reads both
// Nodes' events in one batch.
func TestATokenActsAtEveryNodeOfItsNetwork(t *testing.T) {
	one, two, _, _ := newNodeFixtures(t)
	token, _ := sharedToken(one, two, apppb.TokenLevel_TOKEN_LEVEL_CONTROL, networkScope())
	atOne := one.app.sessionURI(sidA)
	for _, f := range []*fixture{one, two} {
		if code, out := f.api(loopback, token, "session.update", `{"session":"`+atOne+`","title":"renamed"}`); code != 200 {
			t.Fatalf("update one's session: %d %v", code, out)
		}
		if code, out := f.api(loopback, token, "session.read", `{"session":"`+two.app.sessionURI(sidB)+`"}`); code != 200 {
			t.Fatalf("read two's session: %d %v", code, out)
		}
	}
	code, out := two.api(loopback, token, "session.list", `{}`)
	if code != 200 {
		t.Fatalf("list: %d %v", code, out)
	}
	uris := map[string]bool{}
	for _, s := range out["sessions"].([]any) {
		uris[s.(map[string]any)["uri"].(string)] = true
	}
	if !uris[atOne] || !uris[two.app.sessionURI(sidB)] {
		t.Fatalf("two lists %v, not both Nodes' sessions", uris)
	}
	code, out = two.api(loopback, token, "session.create", `{"node":"one","agent":"gate","cwd":"`+jsonPath(realDir(t.TempDir()))+`"}`)
	if code != 200 || !strings.HasPrefix(out["uri"].(string), one.app.nodeURI()) {
		t.Fatalf("create on one from two: %d %v", code, out)
	}
	code, out = two.events(token, "")
	if code != 200 {
		t.Fatalf("events: %d %v", code, out)
	}
	nodes := map[string]bool{}
	for _, e := range out["events"].([]any) {
		nodes[e.(map[string]any)["node"].(string)] = true
	}
	if !nodes[one.app.nodeURI()] || !nodes[two.app.nodeURI()] {
		t.Fatalf("two's events are of %v, not of both Nodes", nodes)
	}
	// The cursor resumes each Node where it was: nothing is read again.
	code, again := two.events(token, "&cursor="+out["cursor"].(string))
	if code != 200 || len(again["events"].([]any)) != 0 {
		t.Fatalf("resumed: %d %v", code, again)
	}
}

// A token revoked at one Node is refused at the other, its stream there
// ends, and no copy brings it back.
func TestARevokedTokenEndsAtEveryNode(t *testing.T) {
	one, two, _, _ := newNodeFixtures(t)
	token, kept := sharedToken(one, two, apppb.TokenLevel_TOKEN_LEVEL_READ, networkScope())
	srv := httptest.NewServer(two.app.APIHandler())
	defer srv.Close()
	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/events", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "text/event-stream")
	res, err := http.DefaultClient.Do(req)
	if err != nil || res.StatusCode != 200 {
		t.Fatalf("stream: %v %v", res, err)
	}
	defer func() { _ = res.Body.Close() }()
	ended := make(chan struct{})
	go func() {
		buf := make([]byte, 4096)
		for {
			if _, err := res.Body.Read(buf); err != nil {
				close(ended)
				return
			}
		}
	}()
	one.must("token.revoke", &apppb.RevokeToken{Id: kept.GetId()})
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		t.Fatal("a token revoked at one streams on at two")
	}
	if code, _ := two.api(loopback, token, "session.list", `{}`); code != http.StatusUnauthorized {
		t.Fatalf("two answered a revoked token %d", code)
	}
	one.app.pullAllTokens(one.ctx)
	two.app.pullAllTokens(two.ctx)
	if _, ok := one.app.liveToken(one.ctx, token); ok {
		t.Fatal("the revoked token came back")
	}
}

// An expired token is refused at a Node that took it from another.
func TestAnExpiredTokenIsRefusedAtANodeThatDidNotMakeIt(t *testing.T) {
	one, two, _, _ := newNodeFixtures(t)
	token, kept := sharedToken(one, two, apppb.TokenLevel_TOKEN_LEVEL_READ, networkScope())
	held, _ := two.app.keptToken(two.ctx, kept.GetId())
	two.expireAt(held, time.Now().Add(-time.Second))
	if code, _ := two.api(loopback, token, "session.list", `{}`); code != http.StatusUnauthorized {
		t.Fatalf("two answered an expired token %d", code)
	}
}

// A token of one Node, project or session reaches nothing else, wherever
// it is presented; a token that only reads acts nowhere.
func TestATokensScopeAndLevelHoldAtEveryNode(t *testing.T) {
	one, two, _, _ := newNodeFixtures(t)
	dir := realDir(t.TempDir())
	one.must("session.create", &apppb.CreateSession{Id: uri.NewID().String(), Cwd: dir, Agent: "gate"})
	atOne, atTwo := one.app.sessionURI(sidA), two.app.sessionURI(sidA)
	node, _ := sharedToken(one, two, apppb.TokenLevel_TOKEN_LEVEL_CONTROL, &apppb.TokenScope{Kind: &apppb.TokenScope_Node{Node: &apppb.TokenNode{}}})
	project, _ := sharedToken(one, two, apppb.TokenLevel_TOKEN_LEVEL_CONTROL, &apppb.TokenScope{Kind: &apppb.TokenScope_Project{Project: &apppb.TokenProject{Dir: dir}}})
	session, _ := sharedToken(one, two, apppb.TokenLevel_TOKEN_LEVEL_CONTROL, &apppb.TokenScope{Kind: &apppb.TokenScope_Session{Session: sidB}})
	reads, _ := sharedToken(one, two, apppb.TokenLevel_TOKEN_LEVEL_READ, networkScope())
	for _, c := range []struct {
		label, token, method, body string
		want                       int
	}{
		{"node token cannot read another Node's operation", node, pluginOpQuery, `{"node":"two","op":"restart"}`, 403},
		{"node token lists limits at its Node", node, "limits.list", "{}", 200},
		{"node token names another Node for limits", node, "limits.list", `{"node":"two"}`, 403},
		{"network read token lists limits at two", reads, "limits.list", `{"node":"two"}`, 200},
		{"node token lists agent at its Node", node, "agent.list", "{}", 200},
		{"node token names another Node for agent", node, "agent.list", `{"node":"two"}`, 403},
		{"network read token lists agent at two", reads, "agent.list", `{"node":"two"}`, 200},
		{"one's node token reads one's session at two", node, "session.read", `{"session":"` + atOne + `"}`, 200},
		{"one's node token reads one's session at two by id", node, "session.read", `{"session":"` + sidA + `"}`, 200},
		{"one's node token reads two's session", node, "session.read", `{"session":"` + atTwo + `"}`, 403},
		{"one's node token makes a session on two", node, "session.create", `{"node":"two","agent":"gate","cwd":"` + jsonPath(dir) + `"}`, 403},
		{"one's project token reads two's session", project, "session.read", `{"session":"` + atTwo + `"}`, 403},
		{"one's project token reads one's session out of it", project, "session.read", `{"session":"` + atOne + `"}`, 403},
		{"one's session token reads the same id on two", session, "session.read", `{"session":"` + two.app.sessionURI(sidB) + `"}`, 403},
		{"one's session token reads its session at two", session, "session.read", `{"session":"` + one.app.sessionURI(sidB) + `"}`, 200},
		{"a reading token sends to one's session from two", reads, "session.send", `{"session":"` + atOne + `","text":"hi"}`, 403},
		{"a reading token archives two's session from one", reads, "session.archive", `{"session":"` + atTwo + `"}`, 403},
	} {
		if code, out := two.api(loopback, c.token, c.method, c.body); code != c.want {
			t.Errorf("%s: %d %v, want %d", c.label, code, out, c.want)
		}
	}
	// Its events are its Node's alone, even read at another.
	code, out := two.events(node, "")
	if code != 200 {
		t.Fatalf("events: %d %v", code, out)
	}
	for _, e := range out["events"].([]any) {
		if n := e.(map[string]any)["node"]; n != one.app.nodeURI() {
			t.Fatalf("one's node token read an event of %v", n)
		}
	}
	if code, _ := two.events(node, "&node=two"); code != http.StatusForbidden {
		t.Fatalf("one's node token asked for two's events: %d", code)
	}
	// A Node is named by its id as well as its name.
	_, oneID := one.app.self()
	code, out = two.events(node, "&node="+uri.ID(oneID).String())
	if code != 200 || len(out["events"].([]any)) == 0 {
		t.Fatalf("one's events asked for by its id: %d %v", code, out)
	}
}

func jsonPath(p string) string { return strings.ReplaceAll(p, `\`, `\\`) }

// A removal wins over a copy that arrives after it, and two tokens of one
// id with different hashes both end.
func TestTokenSyncKeepsRemovalsAndRefusesClashes(t *testing.T) {
	f := newFixture(t)
	_, kept := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_READ, networkScope(), time.Hour)
	stamp := func(hash []byte) *apppb.TokenStamp {
		return &apppb.TokenStamp{Id: kept.GetId(), Hash: hash, ExpiresMs: kept.GetExpiresMs()}
	}
	other := make([]byte, 32)
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		_, err := f.app.takeTokenStamp(tx, stamp(other), time.Now())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, ok := f.app.keptToken(f.ctx, kept.GetId()); ok {
		t.Fatal("a token whose id another Node holds with another hash still works")
	}
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		_, err := f.app.takeToken(tx, nil, &apppb.SharedToken{Token: kept, Hash: other}, time.Now())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, ok := f.app.keptToken(f.ctx, kept.GetId()); ok {
		t.Fatal("a removed token was taken back from another Node")
	}
}

// A copy of a token below or above READ that claims requestInput is one
// token.create would have refused: no Node takes it, though it takes the
// same token at READ.
func TestTokenSyncDropsRequestInputAboveRead(t *testing.T) {
	f := newFixture(t)
	_, made := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_READ, networkScope(), time.Hour)
	share := func(id string, level apppb.TokenLevel) bool {
		t.Helper()
		copied := proto.CloneOf(made)
		copied.Id, copied.Level, copied.RequestInput = id, level, true
		if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
			_, err := f.app.takeToken(tx, nil, &apppb.SharedToken{Token: copied, Hash: make([]byte, 32)}, time.Now())
			return err
		}); err != nil {
			t.Fatal(err)
		}
		_, ok := f.app.keptToken(f.ctx, id)
		return ok
	}
	for i, level := range []apppb.TokenLevel{apppb.TokenLevel_TOKEN_LEVEL_MESSAGE, apppb.TokenLevel_TOKEN_LEVEL_CONTROL, apppb.TokenLevel_TOKEN_LEVEL_MANAGE} {
		if share(fmt.Sprintf("00000000000000a%d", i), level) {
			t.Fatalf("a %v copy with requestInput was taken", level)
		}
	}
	if !share("00000000000000b0", apppb.TokenLevel_TOKEN_LEVEL_READ) {
		t.Fatal("a READ copy with requestInput was not taken")
	}
}

// A token kept before scopes named their Node (a Node's token with none)
// ends, rather than reach every Node's events.
func TestATokenWhoseScopeNamesNoNodeEnds(t *testing.T) {
	f := newFixture(t)
	_, kept := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_READ, &apppb.TokenScope{Kind: &apppb.TokenScope_Node{Node: &apppb.TokenNode{}}}, time.Hour)
	kept.Scope = &apppb.TokenScope{Kind: &apppb.TokenScope_Node{Node: &apppb.TokenNode{}}}
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error { return putMessage(tx, tokens, kept.GetId(), kept) }); err != nil {
		t.Fatal(err)
	}
	if _, ok := f.app.keptToken(f.ctx, kept.GetId()); ok {
		t.Fatal("a Node's token naming no Node still works")
	}
}

func TestTokenSessionListResumesEachNode(t *testing.T) {
	one, two, _, _ := newNodeFixtures(t)
	token, _ := sharedToken(one, two, apppb.TokenLevel_TOKEN_LEVEL_READ, networkScope())
	want := map[string]bool{}
	for _, f := range []*fixture{one, two} {
		for _, id := range []string{sidA, sidB} {
			want[f.app.sessionURI(id)] = true
		}
	}
	cursor := ""
	for len(want) > 0 {
		code, out := one.api(loopback, token, "session.list", `{"limit":1,"cursor":"`+cursor+`"}`)
		rows, _ := out["sessions"].([]any)
		if code != 200 || len(rows) != 1 {
			t.Fatalf("page: %d %v", code, out)
		}
		u := rows[0].(map[string]any)["uri"].(string)
		if !want[u] {
			t.Fatalf("unexpected or duplicate %s", u)
		}
		delete(want, u)
		cursor, _ = out["nextCursor"].(string)
		if (cursor == "") != (len(want) == 0) {
			t.Fatalf("cursor %q with %d left", cursor, len(want))
		}
	}
}

func TestTokenSessionListBeyondDefaultLimit(t *testing.T) {
	f := newFixture(t)
	token, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_READ, networkScope(), time.Hour)
	oldest := uri.NewID().String()
	if err := f.srv.Update(t.Context(), func(tx state.Tx) error {
		for i := range maxListed + 1 {
			id := uri.NewID().String()
			if i == 0 {
				id = oldest
			}
			if err := tx.Put(sessions, id, mustMarshal(&apppb.Session{Id: id, CreatedMs: int64(i + 1)})); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	code, first := f.api(loopback, token, "session.list", `{"limit":0}`)
	rows, _ := first["sessions"].([]any)
	cursor, _ := first["nextCursor"].(string)
	if code != 200 || len(rows) != maxListed || cursor == "" {
		t.Fatalf("first: status %d, %d sessions, cursor %q", code, len(rows), cursor)
	}
	code, last := f.api(loopback, token, "session.list", `{"cursor":"`+cursor+`"}`)
	rows, _ = last["sessions"].([]any)
	if code != 200 || len(rows) != 1 || rows[0].(map[string]any)["id"] != oldest || last["nextCursor"] != nil {
		t.Fatalf("last: %d %v", code, last)
	}
}

func TestTokenPluginOpNamedOwner(t *testing.T) {
	one, two, _, _ := newNodeFixtures(t)
	token, _ := sharedToken(one, two, apppb.TokenLevel_TOKEN_LEVEL_MANAGE, networkScope())
	if code, out := one.api(loopback, token, pluginRestart, `{"instance":"sticky"}`, "Idempotency-Key", "restart"); code != 200 {
		t.Fatal(code, out)
	}
	for _, caller := range []*fixture{one, two} {
		for _, node := range []string{"one", one.app.nodeURI(), one.app.selfID()} {
			query := pluginJSON(map[string]any{"node": node, "op": "restart"})
			if code, out := caller.api(loopback, token, pluginOpQuery, query); code != 200 || out["status"] != "done" {
				t.Fatal(code, out)
			}
		}
	}
}
