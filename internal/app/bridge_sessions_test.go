package app

import (
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

func TestBridgesTellTheEngineWhichSessionAsks(t *testing.T) {
	one, two, oneNodes, twoNodes := bridgeNodes(t)
	id, _ := bridgeTo(t, one, twoNodes.self, "gate", "")
	path, err := one.app.sessionBridgeKey(one.storedProvider(id), sidA)
	if err != nil {
		t.Fatal(err)
	}
	key, _ := os.ReadFile(path)
	// The key alone says which session asks, and two hears it.
	want := "served " + oneNodes.self.String() + " for " + one.app.sessionURI(sidA) + ": hi"
	if status, body := one.ask(id, string(key), "hi"); status != 200 || !strings.Contains(body, want) {
		t.Fatalf("session's own key: %d %s", status, body)
	}
	// The session's agent is told the window of the model answering, to
	// compact within it, and that its requests leave from another Node.
	var seen *Provider
	err = one.app.srv.Update(one.ctx, func(tx state.Tx) error {
		var err error
		seen, _, err = one.app.provider(tx, &apppb.Session{Id: sidA, Agent: "gate", Provider: id})
		return err
	})
	if err != nil || seen.ContextWindow != engineWindow || !seen.Bridged {
		t.Fatalf("provider %+v (%v)", seen, err)
	}
	// Two may ask for the session's own record, over the same channel.
	if status, body := one.ask(id, string(key), "seed"); status != 200 || !strings.Contains(body, "seeded by gate: seed") {
		t.Fatalf("seed: %d %s", status, body)
	}
	// No session shows another's key with its own id.
	forged := strings.Replace(string(key), sidA, sidB, 1)
	if status, _ := one.ask(id, forged, "hi"); status != http.StatusUnauthorized {
		t.Fatalf("a key moved to another session: %d", status)
	}
	// A Node speaks only for its own sessions.
	var got *apppb.BridgeError
	err = one.app.remoteBridge(one.ctx, twoNodes.self, &apppb.EngineOpen{Agent: "gate", Session: two.app.sessionURI(sidA)}, nil,
		&apppb.BridgeTurn{Items: []*apppb.BridgeItem{{Kind: &apppb.BridgeItem_User{User: "hi"}}}},
		func(e *apppb.BridgeEvent) error {
			got = e.GetError()
			return nil
		})
	if err != nil || got == nil {
		t.Fatalf("another Node's session was answered: %v", err)
	}

	// Archived, its runs end on two and its key goes.
	engine := two.app.agent("gate").(*caller)
	one.must("session.archive", &apppb.ArchiveSession{SessionId: sidA})
	deadline := time.Now().Add(5 * time.Second)
	for {
		engine.relMu.Lock()
		released := slices.Contains(engine.released, one.app.sessionURI(sidA))
		engine.relMu.Unlock()
		if released {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("two was never told the archived session is done")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("the archived session's key stayed: %v", err)
	}
}
