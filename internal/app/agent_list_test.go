package app

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Bowl42/vandra/internal/apppb"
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
