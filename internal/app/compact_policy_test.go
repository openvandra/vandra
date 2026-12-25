package app

import (
	"strings"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/apppb"
)

func TestCompactPolicyInheritance(t *testing.T) {
	f, _ := newCompactFixture(t)
	admin, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_MANAGE, networkScope(), time.Hour)
	control, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_CONTROL, networkScope(), time.Hour)
	scoped, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_MANAGE, &apppb.TokenScope{Kind: &apppb.TokenScope_Session{Session: f.app.sessionURI(sid)}}, time.Hour)
	for _, token := range []string{control, scoped} {
		if code, out := f.api(loopback, token, "node.compactPolicy", `{"enabled":false}`); code != 403 {
			t.Fatalf("scope %d %v", code, out)
		}
	}
	check := func(mode string, enabled bool) {
		t.Helper()
		code, out := f.api(loopback, control, "session.compactPolicy", `{"session":"`+sid+`"}`)
		if code != 200 || out["mode"] != mode || out["enabled"] != enabled {
			t.Fatalf("policy %d %v", code, out)
		}
	}
	check("inherit", true)
	if code, out := f.api(loopback, admin, "node.compactPolicy", `{"enabled":false}`); code != 200 || out["enabled"] != false {
		t.Fatalf("global %d %v", code, out)
	}
	check("inherit", false)
	for _, mode := range []string{"on", "off", "inherit"} {
		if code, out := f.api(loopback, control, "session.update", `{"session":"`+sid+`","compactPriority":"`+mode+`"}`); code != 200 {
			t.Fatalf("set %d %v", code, out)
		}
		check(mode, mode == "on")
	}
}

func TestCompactPolicyRejectsAgentChanges(t *testing.T) {
	f, _ := newCompactFixture(t)
	for _, field := range []string{"compactPriority", "compact_priority"} {
		_, err := f.app.updateTool(f.ctx, sid, nil, []byte(`{"title":"unexpected","`+field+`":"off"}`))
		if err == nil || !strings.Contains(err.Error(), "compactPriority") {
			t.Fatalf("agent update %v", err)
		}
		if s := f.session(sid); s.Title == "unexpected" || s.CompactPriority != "" {
			t.Fatal("partially applied agent update")
		}
	}
}

func TestCompactPolicyWholeNodeScope(t *testing.T) {
	one, two, _, _ := newNodeFixtures(t)
	node, _ := sharedToken(one, two, apppb.TokenLevel_TOKEN_LEVEL_MANAGE, &apppb.TokenScope{Kind: &apppb.TokenScope_Node{Node: &apppb.TokenNode{}}})
	project, _ := one.newToken(apppb.TokenLevel_TOKEN_LEVEL_MANAGE, &apppb.TokenScope{Kind: &apppb.TokenScope_Project{Project: &apppb.TokenProject{Dir: realDir(t.TempDir())}}}, time.Hour)
	for _, test := range []struct {
		f     *fixture
		token string
		want  int
	}{{one, node, 200}, {two, node, 403}, {one, project, 403}} {
		code, out := test.f.api(loopback, test.token, "node.compactPolicy", `{"enabled":false}`)
		if code != test.want {
			t.Errorf("policy %d %v want %d", code, out, test.want)
		}
	}
}

func TestCompactPolicyReadAndMessage(t *testing.T) {
	f, _ := newCompactFixture(t)
	for _, level := range []apppb.TokenLevel{apppb.TokenLevel_TOKEN_LEVEL_READ, apppb.TokenLevel_TOKEN_LEVEL_MESSAGE} {
		token, _ := f.newToken(level, networkScope(), time.Hour)
		for _, tc := range []struct {
			method, body string
			want         int
		}{
			{"session.compactPolicy", `{"session":"` + sid + `"}`, 200},
			{"node.compactPolicy", `{"enabled":false}`, 403},
			{"session.update", `{"session":"` + sid + `","compactPriority":"on"}`, 403},
			{"session.compact", `{"session":"` + sid + `","priority":"urgent"}`, 403},
		} {
			if code, out := f.api(loopback, token, tc.method, tc.body); code != tc.want {
				t.Errorf("%v %s %d %v", level, tc.method, code, out)
			}
		}
	}
}
