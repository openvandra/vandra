package app

import (
	"testing"

	"github.com/Bowl42/vandra/internal/apppb"
)

// A session through an Exit with no model chosen names one the Exit
// offers, not its own agent's default, which the Exit may refuse.
func TestExitDefaultModelIsOffered(t *testing.T) {
	a := &App{}
	a.exitDiscovery.entries = map[string]exitDiscoveryEntry{"exit": {engines: &apppb.Engines{Engines: []*apppb.Engine{{
		Agent:     "synthetic",
		Own:       true,
		Models:    []*apppb.Model{{Id: "", StandsFor: "Small"}, {Id: "large", Name: "Large"}, {Id: "small", Name: "Small"}},
		Providers: []*apppb.EngineProvider{{Id: "endpoint", Models: []string{"endpoint-model"}}, {Id: "unnamed"}},
	}}}}}
	for _, c := range []struct{ engine, provider, want string }{
		{"synthetic", "", "small"},
		{"synthetic", "endpoint", "endpoint-model"},
		{"synthetic", "unnamed", ""},
		{"other", "", ""},
	} {
		p := &apppb.Provider{ExitId: "exit", Engine: c.engine, EngineProvider: c.provider}
		if got := a.exitDefaultModel(p); got != c.want {
			t.Errorf("%s/%s: got %q, want %q", c.engine, c.provider, got, c.want)
		}
	}
}
