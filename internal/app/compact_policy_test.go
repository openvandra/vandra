package app

import (
	"github.com/Bowl42/vandra/internal/apppb"
	"testing"
	"time"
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
