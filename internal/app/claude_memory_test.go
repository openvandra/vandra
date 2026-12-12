package app

import (
	"strings"
	"testing"
	"time"

	"github.com/Bowl42/vandra/internal/apppb"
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
