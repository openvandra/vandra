package pi

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
)

// assistantLine is a session file's reply from provider/model, having used
// input tokens, as pi writes it.
func assistantLine(provider, model string, input int64) []byte {
	b, _ := json.Marshal(entry{
		Type: "message",
		Message: &message{
			Role:      "assistant",
			Provider:  provider,
			Model:     model,
			Timestamp: 1700000000000,
			Usage:     &usage{Input: input},
		},
	})
	return b
}

// A reply's share of its context shows for a model the prices do not
// cover, from the window pi named at the turn; without that, the meter
// leaves the window to the prices (zero here).
func TestMeterReportsThePiModelsContextWindow(t *testing.T) {
	a := &Agent{}
	m := a.Meter()
	line := assistantLine("deepseek", "deepseek-chat", 5000)

	if u := m.Line(line); len(u) != 1 || u[0].Window != 0 {
		t.Fatalf("unlearnt window = %v, want one reply with window 0", u)
	}

	a.learnWindow("deepseek", "deepseek-chat", 65536)
	u := m.Line(line)
	if len(u) != 1 || u[0].Window != 65536 || u[0].Tokens.Input != 5000 {
		t.Fatalf("learnt window = %v, want one reply with window 65536 and 5000 input", u)
	}
}

func TestFlashWindowForAnEndpointAndItsPastSessions(t *testing.T) {
	p, _ := providerFor(&app.Provider{ID: "endpoint", Models: []string{"other"}}, "deepseek-flash")
	if p.ContextWindow != 0 || len(p.ModelWindows) != 1 || p.ModelWindows["deepseek-flash"] != 1_048_576 {
		t.Fatalf("registered windows %v, %d", p.ModelWindows, p.ContextWindow)
	}
	got, err := new(Agent).ContextWindows(t.Context(), []*apppb.PluginContextWindow{
		{Model: "deepseek-flash"},
		{Model: "deepseek/deepseek-flash"},
		{ReportedModel: "deepseek-v4-flash"},
		{Model: "deepseek-flash", ReportedWindow: 128_000},
		{Model: "deepseek-flash", ProviderWindow: 64_000, ReportedWindow: 128_000},
		{Model: "other"},
	})
	if err != nil || !slices.Equal(got, []int64{1_048_576, 1_048_576, 1_048_576, 128_000, 64_000, 0}) {
		t.Fatalf("windows %v, %v", got, err)
	}
}

func TestPastSessionsUsePiWindowsByProvider(t *testing.T) {
	a := new(Agent)
	a.learnWindow("deepseek", "deepseek-flash", 128_000)
	a.learnWindow(providerPrefix+"endpoint", "deepseek-flash", 256_000)
	a.learnWindow(providerPrefix+"endpoint", "org/private", 96_000)
	got, err := a.ContextWindows(t.Context(), []*apppb.PluginContextWindow{
		{Model: "deepseek/deepseek-flash"},
		{Model: "deepseek/deepseek-flash", ReportedModel: "deepseek-flash"},
		{Provider: "endpoint", Model: "deepseek/deepseek-flash"},
		{Provider: "endpoint", Model: "org/private"},
		{Provider: "endpoint", ReportedModel: "deepseek-flash"},
		{Model: "deepseek/deepseek-flash", ReportedWindow: 64_000},
		{Model: "other/deepseek-flash"},
	})
	if err != nil || !slices.Equal(got, []int64{128_000, 128_000, 256_000, 96_000, 256_000, 64_000, 1_048_576}) {
		t.Fatalf("windows %v, %v", got, err)
	}
}

func TestFlashFallbackForModelsDiscoveredByTheExtension(t *testing.T) {
	p, picked := providerFor(&app.Provider{ID: "endpoint"}, "")
	if picked != "" || len(p.Models) != 0 || p.ContextWindow != 0 {
		t.Fatalf("unexpected selection %q or provider defaults %+v", picked, p)
	}
	for _, id := range []string{"deepseek-flash", "deepseek-v4-flash"} {
		if n := p.ModelWindows[id]; n != 1_048_576 {
			t.Errorf("fallback for %s = %d", id, n)
		}
	}
}

// A bridge's model id is its answering Node's whole: a vendor prefix is not
// pi's to strip, or the bridge would be asked for another model.
func TestABridgedModelKeepsItsVendor(t *testing.T) {
	for _, tc := range []struct {
		bridged bool
		want    string
	}{{true, "vendor/model"}, {false, "model"}} {
		p, picked := providerFor(&app.Provider{ID: "b", Bridged: tc.bridged}, "vendor/model")
		if picked != p.ID+"/"+tc.want || !slices.Contains(p.Models, tc.want) {
			t.Errorf("bridged %v: picked %q among %v, want %q", tc.bridged, picked, p.Models, tc.want)
		}
	}
}
