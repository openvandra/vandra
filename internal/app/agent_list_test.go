package app

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// A token of the least level and the narrowest scope learns the ids it
// starts sessions with, a provider's among them, and nothing of the
// provider's address or key.
func TestAgentListGivesATokenIdsAndNoSecrets(t *testing.T) {
	f := newProvidedFixture(t)
	f.must("provider.save", endpoint("relay-model"))
	_, in := f.tempProject()
	token, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_READ, &apppb.TokenScope{Kind: &apppb.TokenScope_Session{Session: in}}, time.Hour)
	code, got := f.api(loopback, token, "agent.list", "{}")
	if code != http.StatusOK {
		t.Fatalf("agent.list: %d %v", code, got)
	}
	b, _ := json.Marshal(got)
	said := string(b)
	for _, want := range []string{`"id":"gate"`, `"id":"` + pid + `"`, `"name":"Relay"`, `"relay-model"`} {
		if !strings.Contains(said, want) {
			t.Errorf("no %s in %s", want, said)
		}
	}
	hint := f.providerRow().GetKeyHint()
	for _, secretly := range []string{"relay.example", secret, secret[4:20], hint} {
		if secretly != "" && strings.Contains(said, secretly) {
			t.Errorf("agent.list says %q: %s", secretly, said)
		}
	}
}

// An Exit's provider is listed only while this Node takes Exits: while it
// takes none, a session started through it would be refused.
func TestAgentListLeavesOutExitsWhileTheyAreOff(t *testing.T) {
	f := newProvidedFixture(t)
	row, _ := proto.Marshal(&apppb.Provider{Id: pid, Name: "Lent", Kind: apppb.ProviderKind_PROVIDER_KIND_BRIDGE, ExitId: "exit-1", Engine: "claude"})
	if err := f.app.srv.Update(f.ctx, func(tx state.Tx) error { return tx.Put(providers, pid, row) }); err != nil {
		t.Fatal(err)
	}
	token, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_READ, networkScope(), time.Hour)
	for _, off := range []bool{false, true} {
		f.app.exitOff.Store(off)
		code, got := f.api(loopback, token, "agent.list", "{}")
		b, _ := json.Marshal(got)
		if listed := strings.Contains(string(b), `"name":"Lent"`); code != http.StatusOK || listed == off {
			t.Errorf("Exits off %v: %d, listed %v: %s", off, code, listed, b)
		}
	}
}
