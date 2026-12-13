package pi

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/Bowl42/vandra/internal/app"
	"github.com/Bowl42/vandra/internal/apppb"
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
		{ReportedModel: "deepseek-v4-flash"},
		{Model: "deepseek-flash", ReportedWindow: 128_000},
		{Model: "deepseek-flash", ProviderWindow: 64_000, ReportedWindow: 128_000},
		{Model: "other"},
	})
	if err != nil || !slices.Equal(got, []int64{1_048_576, 1_048_576, 128_000, 64_000, 0}) {
		t.Fatalf("windows %v, %v", got, err)
	}
}
