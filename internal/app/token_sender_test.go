package app

import (
	"net/http"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/apppb"
)

// A message sent with a token is marked with the token, by its name when
// sent, where people see it (its queue entry, the turn it starts, and the
// turn it is given to while running), while its agent is given just its
// text, as from a device. A device's message carries no mark, and the
// mark stays as it was when the token is revoked.
func TestAMessageSentWithATokenIsMarkedForPeopleAlone(t *testing.T) {
	f := newFixture(t)
	create(f)
	token, kept := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_MESSAGE, networkScope(), time.Hour)
	sendWith := func(text string, steer bool) {
		t.Helper()
		body := `{"session":"` + sid + `","text":"` + text + `"`
		if steer {
			body += `,"steer":true`
		}
		if code, out := f.api(loopback, token, "session.send", body+"}"); code != http.StatusOK {
			t.Fatalf("send %q: %d %v", text, code, out)
		}
	}
	marked := func(what string, v *apppb.TokenSender) {
		t.Helper()
		if v.GetId() != kept.GetId() || v.GetName() != kept.GetName() {
			t.Fatalf("%s marked %v, want token %s %q", what, v, kept.GetId(), kept.GetName())
		}
	}

	sendWith("from outside", false)
	f.started("from outside")
	marked("the turn it started", f.turn(1).GetViaToken())

	f.must("session.send", send("from a device"))
	sendWith("queued from outside", false)
	q := f.queue(sid)
	if len(q) != 2 || q[0].GetViaToken() != nil {
		t.Fatalf("queue %v", q)
	}
	marked("its queue entry", q[1].GetViaToken())

	sendWith("now from outside", true)
	f.steered("now from outside")
	f.must("session.send", &apppb.SendMessage{SessionId: sid, Text: "now from a device", Steer: true})
	f.steered("now from a device")
	// Read after the transaction that gave the steer to the agent.
	steers := f.turnAt(sid, turnID(1)).GetTokenSteers()
	if len(steers) != 1 || steers[0].GetText() != "now from outside" {
		t.Fatalf("token steers %v", steers)
	}
	marked("the turn it was given to", steers[0].GetViaToken())

	f.must("token.revoke", &apppb.RevokeToken{Id: kept.GetId()})
	f.agent.release <- nil
	f.started("from a device")
	if f.turn(2).GetViaToken() != nil {
		t.Fatalf("a device's turn marked %v", f.turn(2).GetViaToken())
	}
	f.agent.release <- nil
	f.started("queued from outside")
	marked("a turn started after its token was revoked", f.turn(3).GetViaToken())
	marked("the turn it started, after its token was revoked", f.turn(1).GetViaToken())
	f.agent.release <- nil
	f.waitIdle(sid)
}
