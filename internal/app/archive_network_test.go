package app

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
)

// The old routes unlisted both sessions even when cascade was omitted.
type legacyArchive struct{ called atomic.Bool }

func (l *legacyArchive) Query(context.Context, keywire.Peer, []byte) ([]byte, error) {
	l.called.Store(true)
	return mustMarshal(&apppb.SessionActed{Result: `{"status":"archived"}`}), nil
}

type legacyCapabilities struct{}

func (legacyCapabilities) Query(context.Context, keywire.Peer, []byte) ([]byte, error) {
	return mustMarshal(&apppb.SessionCapabilities{ClaudeAutoMemory: true}), nil
}

func TestArchiveNeverCallsLegacyTarget(t *testing.T) {
	p := newNodePair(t)
	n, back := p.nodes()
	one, _ := newMessagingFixture(t, func(a *App) { a.Nodes = n })
	old, err := state.Open(t.Context(), state.Options{Store: memStore()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = old.Close() })
	l := &legacyArchive{}
	if err := old.HandleQuery(sessionCapabilitiesQuery, legacyCapabilities{}, state.Nodes); err != nil {
		t.Fatal(err)
	}
	// Even a target with both routes must explicitly advertise safe semantics.
	for _, route := range []string{actQuery, archiveActQuery} {
		if err := old.HandleQuery(route, l, state.Nodes); err != nil {
			t.Fatal(err)
		}
	}
	for _, route := range []string{tokenForwardCommand, tokenArchiveCommand} {
		if err := old.HandleUnlocked(route, func(context.Context, state.UnlockedCall) error {
			l.called.Store(true)
			return nil
		}, state.Nodes); err != nil {
			t.Fatal(err)
		}
	}
	defer t.Cleanup(one.stop)
	p.wire(n, back, one.srv, old)
	target := (&App{Nodes: back}).sessionURI(sidA)
	token, _ := one.newToken(apppb.TokenLevel_TOKEN_LEVEL_CONTROL, networkScope(), time.Hour)
	for _, cascade := range []bool{false, true} {
		args := map[string]any{"session": target, "cascade": cascade}
		if got := one.tried(sidB, "session_archive", args); !strings.Contains(got, "upgrade_required") {
			t.Errorf("session: %s", got)
		}
		if failed, got := one.mcpCall(token, "session_archive", args); !failed || !strings.Contains(got, "upgrade_required") {
			t.Errorf("token: %s", got)
		}
	}
	if l.called.Load() {
		t.Fatal("sent an archive to an old route")
	}
}

func TestArchiveLegacyCallerGetsFailure(t *testing.T) {
	one, two, n, _ := newNodeFixtures(t)
	child := two.startedChild("review", 4)
	two.waitIdle(child)
	two.waitIdle(sidA)
	_, token := sharedToken(one, two, apppb.TokenLevel_TOKEN_LEVEL_CONTROL, networkScope())
	cl, err := n.Client(one.ctx, n.other.ID)
	if err != nil {
		t.Fatal(err)
	}
	target := two.app.sessionURI(sidA)
	check := func(path string, err error) {
		t.Helper()
		if _, code, _ := apiFailure(err); code != "upgrade_required" {
			t.Errorf("%s got %v", path, err)
		}
	}
	_, err = cl.Query(one.ctx, actQuery, mustMarshal(&apppb.SessionAct{
		Caller: one.app.sessionURI(sidB), Approved: true, Tool: "session_archive", Args: []byte(`{"Session":"` + target + `"}`),
	}))
	check("session.act", err)
	// HTTP and MCP on an old Node share the token.call adapter.
	id := [16]byte{7}
	_, err = cl.CommandResult(one.ctx, id, tokenForwardCommand, mustMarshal(&apppb.ForwardTokenCall{
		Token: token.Id, Method: "session.archive", CommandId: id[:], Payload: mustMarshal(&apppb.ArchiveSession{SessionId: target}),
	}))
	check("token.call", err)
	if two.session(sidA).Unlisted || two.session(child).Unlisted {
		t.Fatal("legacy request changed the tree")
	}
}

func TestArchiveNetworkReplay(t *testing.T) {
	one, two, _, _ := newNodeFixtures(t)
	child := two.startedChild("review", 4)
	two.waitIdle(child)
	two.waitIdle(sidA)
	title := strings.Repeat("x", 190)
	two.must("session.update", &apppb.UpdateSession{SessionId: child, Title: &title})
	token, _ := sharedToken(one, two, apppb.TokenLevel_TOKEN_LEVEL_CONTROL, networkScope())
	target := two.app.sessionURI(sidA)
	refused := func() {
		t.Helper()
		status, got := one.api(loopback, token, "session.archive", `{"session":"`+target+`"}`, "Idempotency-Key", "preview")
		if status != 422 || got["code"] != codeHasDescendants || !strings.Contains(got["message"].(string), title) {
			t.Fatalf("refusal: %d %v", status, got)
		}
	}
	refused()
	if failed, got := one.mcpCall(token, "session_archive", map[string]any{"session": target}); !failed || !strings.Contains(got, title) {
		t.Fatalf("MCP refusal: %s", got)
	}
	for range 2 {
		status, got := one.api(loopback, token, "session.archive", `{"session":"`+target+`","cascade":true}`, "Idempotency-Key", "archive")
		if status != 200 || got["status"] != "archived" || got["cascaded"].([]any)[0].(map[string]any)["id"] != child {
			t.Fatalf("archive: %d %v", status, got)
		}
	}
	refused()
	if !two.session(sidA).Unlisted || !two.session(child).Unlisted {
		t.Fatal("remote cascade did not archive both sessions")
	}
}
