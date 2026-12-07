package acpagent

import (
	"bytes"
	"testing"

	"github.com/Bowl42/vandra/internal/app/acp"
)

// A turn's usage sums its requests' prompts, far past the window: the
// context counted is what the agent said it held, unknown where it said
// nothing.
func TestATurnsContextIsWhatTheAgentSaidItHeld(t *testing.T) {
	meter := (&Agent{}).Meter()
	for _, said := range []int64{1200, 0} {
		var buf bytes.Buffer
		r := newRecorder(&Agent{}, &buf, nil)
		r.update(acp.SessionUpdate{SessionUpdate: acp.UpdateUsage, Used: said, Size: 200_000})
		if err := r.stop(acp.PromptResponse{StopReason: acp.StopEndTurn, Usage: &acp.PromptUsage{
			InputTokens: 50_000, CachedReadTokens: 900_000, OutputTokens: 3_000,
		}}, false); err != nil {
			t.Fatal(err)
		}
		got := meter.Line(bytes.TrimSpace(buf.Bytes()))
		if len(got) != 1 {
			t.Fatalf("said %d: %d usages", said, len(got))
		}
		u := got[0]
		want := said
		if said == 0 {
			want = -1
		}
		if u.Context != want || u.Window != 200_000 || u.Tokens.Prompt() != 950_000 || u.Tokens.Output != 3_000 {
			t.Fatalf("said %d: %+v", said, u)
		}
	}
}
