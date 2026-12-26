package api

import (
	"testing"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
)

// Every caller's api.catalogue answer is one query's answer: past
// keywire's limit, the catalogue fails for everyone of that class.
func TestEveryCataloguesAnswerFitsAQuery(t *testing.T) {
	limit := state.DefaultLimits().MaxQueryResult
	answers := map[string]func() ([]byte, error){
		"token": func() ([]byte, error) { return TokenDescriptors(apppb.TokenLevel_TOKEN_LEVEL_MANAGE) },
	}
	for name, c := range map[string]Callers{"device": ByDevice, "node": ByNode, "guest": ByGuest, "session": BySession} {
		answers[name] = func() ([]byte, error) { return Descriptors(c) }
	}
	for name, answer := range answers {
		b, err := answer()
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("%s: %d bytes of %d", name, len(b), limit)
		if len(b) > limit {
			t.Errorf("%s's catalogue is %d bytes, past a query's %d", name, len(b), limit)
		}
	}
}
