package app

import (
	"testing"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func TestIdleCompactThresholdTokenScope(t *testing.T) {
	f, _ := idleFixture(t)
	_, other := f.tempProject()
	scope := &apppb.TokenScope{Kind: &apppb.TokenScope_Session{Session: f.app.sessionURI(sid)}}
	admin, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_MANAGE, networkScope(), time.Hour)
	scoped, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_MANAGE, scope, time.Hour)
	control, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_CONTROL, scope, time.Hour)
	message, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_MESSAGE, networkScope(), time.Hour)

	const node = `{"compactThreshold":210000}`
	const update = `{"session":"` + sid + `","compactThreshold":0}`
	for _, tc := range []struct {
		token, method, body string
		want                int
	}{
		{admin, "node.compactPolicy", node, 200},
		{scoped, "node.compactPolicy", `{"compactThreshold":0}`, 403},
		{message, "session.update", update, 403},
		{control, "session.update", `{"session":"` + other + `","compactThreshold":0}`, 403},
		{control, "session.update", update, 200},
	} {
		if code, out := f.api(loopback, tc.token, tc.method, tc.body); code != tc.want {
			t.Fatalf("%s %s: %d %v", tc.method, tc.body, code, out)
		}
	}
	if s := f.session(sid); s.CompactThreshold == nil || s.GetCompactThreshold() != 0 || f.session(other).CompactThreshold != nil {
		t.Fatal("session override did not stay in scope")
	}
	if code, out := f.api(loopback, control, "session.update", `{"session":"`+sid+`","compactThreshold":-1}`); code != 200 {
		t.Fatalf("restore inheritance: %d %v", code, out)
	}
	code, out := f.api(loopback, control, "session.compactPolicy", `{"session":"`+sid+`"}`)
	if code != 200 || out["compactThreshold"] != float64(210000) || f.session(sid).CompactThreshold != nil {
		t.Fatalf("inherited policy: %d %v", code, out)
	}
}

func TestIdleCompactThresholdRejectsManagingGuest(t *testing.T) {
	f, _ := idleFixture(t)
	grant := &apppb.Grant{Session: sid, Level: apppb.ShareLevel_SHARE_LEVEL_MANAGE}
	err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		m := &apppb.UpdateSession{Title: proto.String("unexpected"), CompactThreshold: proto.Int32(0)}
		return f.app.manageCommand(f.ctx, state.Call{Tx: tx, Payload: mustMarshal(m)}, "session.update", grant, &apppb.Guest{})
	})
	if s := f.session(sid); rejected(err) != "forbidden" || s.Title == "unexpected" || s.CompactThreshold != nil {
		t.Fatalf("guest policy change: %v", err)
	}
}

func TestIdleCompactThresholdRequiresAgentSupport(t *testing.T) {
	f, _ := newCompactFixture(t)
	f.reject("invalid", "session.update", &apppb.UpdateSession{SessionId: sid, CompactThreshold: proto.Int32(210000)})
}
