package pi

import (
	"encoding/json"
	"testing"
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
