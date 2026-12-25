package app

import (
	"strings"
	"testing"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func TestBridgeChoiceIsValidatedByTheSessionNode(t *testing.T) {
	one, two, _, twoNodes := bridgeNodes(t)
	foreign, _ := bridgeTo(t, one, twoNodes.self, "gate", "")
	create := &apppb.CreateSession{Id: "ccccccccccccccccccccccccca", Agent: "gate", Cwd: t.TempDir(), Provider: foreign}
	two.reject("invalid", "session.create", create)
	if _, ok := two.rows(sessions)[create.GetId()]; ok {
		t.Fatal("foreign bridge created a session")
	}
	two.reject("invalid", "session.update", &apppb.UpdateSession{SessionId: sidA, Provider: proto.String(foreign), Model: proto.String(""), Effort: proto.String("")})
	if two.session(sidA).GetProvider() != "" {
		t.Fatal("foreign bridge replaced the session choice")
	}

	local, _ := bridgeTo(t, two, twoNodes.self, "gate", "")
	create.Provider = local
	two.must("session.create", create)
	two.must("session.update", &apppb.UpdateSession{SessionId: sidA, Provider: proto.String(local), Model: proto.String(""), Effort: proto.String("")})
	for _, id := range []string{create.GetId(), sidA} {
		if err := two.srv.Update(two.ctx, func(tx state.Tx) error {
			s, err := loadSession(tx, id)
			if err != nil {
				return err
			}
			p, refused, err := two.app.turnProvider(tx, s)
			if err != nil {
				return err
			}
			if refused != "" || p == nil || p.ID != local || !p.Bridged {
				t.Fatalf("local bridge cannot run: %v, %q", p, refused)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		two.send(id, "hello")
		two.waitIdle(id)
		if reply := two.said(id); !strings.Contains(reply, "hello") {
			t.Fatalf("local bridge's first turn failed: %q", reply)
		}
	}
}
