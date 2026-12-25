package app

import (
	"strings"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

type memoryGate struct{ *gate }

func (memoryGate) SupportsClaudeMemory() {}

func TestClaudeMemoryControl(t *testing.T) {
	f := newFixture(t)
	f.app.offerAgent(f.ctx, Offered{ID: "claude", Name: "Claude", Agent: memoryGate{f.agent}}, "", false)
	control, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_CONTROL, networkScope(), time.Hour)
	message, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_MESSAGE, networkScope(), time.Hour)
	body := `{"agent":"claude","cwd":"` + jsonPath(realDir(t.TempDir())) + `","claude_auto_memory":"off"}`
	code, out := f.api(loopback, control, "session.create", body)
	if code != 200 {
		t.Fatalf("create: %d %v", code, out)
	}
	id := out["id"].(string)
	update := `{"session":"` + id + `","claude_auto_memory":"on"}`
	check := func(want string) {
		t.Helper()
		code, out := f.api(loopback, message, "session.list", "{}")
		if code != 200 || out["sessions"].([]any)[0].(map[string]any)["claude_auto_memory"] != want {
			t.Fatalf("want %s: %d %v", want, code, out)
		}
	}
	check("off")
	for _, test := range []struct {
		token, method, body string
		want                int
	}{
		{message, "session.create", body, 403},
		{message, "session.update", update, 403},
		{control, "session.update", strings.Replace(update, `"on"`, `"invalid"`, 1), 400},
		{control, "session.update", `{"session":"` + id + `","title":"renamed"}`, 200},
	} {
		if code, out := f.api(loopback, test.token, test.method, test.body); code != test.want {
			t.Fatalf("%s: %d %v", test.method, code, out)
		}
	}
	check("off")
	for _, value := range []string{"on", "default"} {
		if code, out := f.api(loopback, control, "session.update", strings.Replace(update, `"on"`, `"`+value+`"`, 1)); code != 200 {
			t.Fatalf("update: %d %v", code, out)
		}
		check(value)
	}
	_, other := f.tempProject()
	for method, input := range map[string]string{
		"session.create": strings.Replace(body, `"claude"`, `"gate"`, 1),
		"session.update": strings.Replace(update, id, other, 1),
	} {
		if code, out := f.api(loopback, control, method, input); code != 400 || !strings.Contains(out["message"].(string), "claude_auto_memory") {
			t.Fatalf("%s: %d %v", method, code, out)
		}
	}
}

func TestMCPMemoryChangeLeavesRunningTurnAlone(t *testing.T) {
	f := newFixture(t)
	f.app.offerAgent(f.ctx, Offered{ID: "claude", Name: "Claude", Agent: memoryGate{f.agent}}, "", false)
	token, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_CONTROL, networkScope(), time.Hour)
	f.must("session.create", &apppb.CreateSession{Agent: "claude", Id: sid, Cwd: t.TempDir()})
	f.must("session.send", send("hello"))
	f.started("hello")
	w := f.mcp(loopback, token, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"session_update","arguments":{"session":"`+sid+`","claude_auto_memory":"off"}}}`)
	if s := f.session(sid); w.Code != 200 || s.GetClaudeAutoMemory() != "off" || s.GetState() != apppb.SessionState_SESSION_STATE_RUNNING {
		t.Fatalf("update: %d %s, session %v", w.Code, w.Body, s)
	}
	f.agent.release <- nil
	f.waitIdle(sid)
	equal(t, f.items(sid), "user:hello", "agent:hi")
}

func TestClaudeMemoryCopyInheritsUnlessOverridden(t *testing.T) {
	f := newFixture(t)
	f.agent.bind = true
	f.app.offerAgent(f.ctx, Offered{ID: "claude", Name: "Claude", Agent: memoryGate{f.agent}}, "", false)
	token, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_CONTROL, networkScope(), time.Hour)
	f.must("session.create", &apppb.CreateSession{Agent: "claude", Id: sid, Cwd: t.TempDir(), ClaudeAutoMemory: proto.String("off")})
	f.must("session.send", send("hello"))
	f.started("hello")
	f.agent.release <- nil
	f.waitIdle(sid)
	f.must("session.create", &apppb.CreateSession{Id: otherSid, Copy: sid})
	if got := f.session(otherSid).GetClaudeAutoMemory(); got != "off" {
		t.Fatalf("fork: %q", got)
	}
	for fields, want := range map[string]string{"": "off", `,"claude_auto_memory":"default"`: "", `,"claude_auto_memory":"on"`: "on"} {
		code, out := f.api(loopback, token, "session.create", `{"copy":"`+sid+`"`+fields+`}`)
		if code != 200 || f.session(out["id"].(string)).GetClaudeAutoMemory() != want {
			t.Fatalf("copy %s: %d %v", fields, code, out)
		}
	}
}

func TestRemoteClaudeMemoryRequiresPositiveCapability(t *testing.T) {
	one, two, nodes, _ := newNodeFixtures(t)
	token, _ := sharedToken(one, two, apppb.TokenLevel_TOKEN_LEVEL_CONTROL, networkScope())
	c, err := one.app.callerOf(one.ctx, sidA)
	if err != nil {
		t.Fatal(err)
	}
	c.approved = true
	target := two.app.sessionURI(sidB)
	off := proto.String("off")
	for tool, in := range map[string]any{
		"session_create": startArgs{Agent: "claude", ClaudeAutoMemory: off, Cwd: t.TempDir()},
		"session_update": updateArgs{Session: target, ClaudeAutoMemory: off, Title: proto.String("changed")},
	} {
		if _, err := one.app.actOn(one.ctx, nodes.other.ID, c, tool, in); err == nil || !strings.Contains(err.Error(), "did not confirm") {
			t.Fatalf("%s: %v", tool, err)
		}
	}
	create := `{"node":"two","agent":"claude","cwd":"` + jsonPath(realDir(t.TempDir())) + `","claude_auto_memory":"off"}`
	for method, body := range map[string]string{"session.create": create, "session.update": `{"session":"` + target + `","title":"changed","claude_auto_memory":"on"}`} {
		if code, out := one.api(loopback, token, method, body); code == 200 || out["code"] != "unsupported" {
			t.Fatalf("%s: %d %v", method, code, out)
		}
	}
	if two.session(sidB).GetTitle() != "title b" || len(two.rows(sessions)) != 2 {
		t.Fatal("unsupported request changed remote sessions")
	}
	two.app.offerAgent(two.ctx, Offered{ID: "claude", Name: "Claude", Agent: memoryGate{two.agent}}, "", false)
	code, out := one.api(loopback, token, "session.create", create)
	if code != 200 {
		t.Fatalf("create: %d %v", code, out)
	}
	id := out["id"].(string)
	if two.session(id).GetClaudeAutoMemory() != "off" {
		t.Fatal("remote create lost off")
	}
	if _, err := one.app.actOn(one.ctx, nodes.other.ID, c, "session_update", updateArgs{Session: two.app.sessionURI(id), ClaudeAutoMemory: proto.String("on")}); err != nil || two.session(id).GetClaudeAutoMemory() != "on" {
		t.Fatalf("remote update: %v", err)
	}
}
