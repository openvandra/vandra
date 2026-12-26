package acpagent

import (
	"bytes"
	"testing"

	"github.com/openvandra/vandra/internal/app/acp"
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

func TestMeterCountsSeparateThoughtTokensWithoutDoubleCounting(t *testing.T) {
	meter := (&Agent{}).Meter()
	cases := []struct {
		name    string
		usage   acp.PromptUsage
		wantOut int64
	}{
		{
			name:    "separate with matching total",
			usage:   acp.PromptUsage{InputTokens: 1000, OutputTokens: 200, ThoughtTokens: 800, TotalTokens: 2000},
			wantOut: 1000,
		},
		{
			name:    "separate without total",
			usage:   acp.PromptUsage{InputTokens: 1000, OutputTokens: 200, ThoughtTokens: 800},
			wantOut: 1000,
		},
		{
			name:    "included in outputTokens plain",
			usage:   acp.PromptUsage{InputTokens: 1000, OutputTokens: 1000, ThoughtTokens: 800, TotalTokens: 2000},
			wantOut: 1000,
		},
		{
			name:    "included in outputTokens with cache",
			usage:   acp.PromptUsage{InputTokens: 600, CachedReadTokens: 400, OutputTokens: 1000, ThoughtTokens: 800, TotalTokens: 2000},
			wantOut: 1000,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			r := newRecorder(&Agent{}, &buf, nil)
			if err := r.stop(acp.PromptResponse{StopReason: acp.StopEndTurn, Usage: &tc.usage}, false); err != nil {
				t.Fatal(err)
			}
			got := meter.Line(bytes.TrimSpace(buf.Bytes()))
			if len(got) != 1 || got[0].Tokens.Output != tc.wantOut {
				t.Fatalf("got %+v, want output %d", got, tc.wantOut)
			}
		})
	}
}

func TestMeterResolvesProviderAndCanonicalModelOnRead(t *testing.T) {
	var buf bytes.Buffer
	r := newRecorder(&Agent{}, &buf, nil)
	r.model = "gemini-pro-orchestrator-neon"
	if err := r.stop(acp.PromptResponse{StopReason: acp.StopEndTurn, Usage: &acp.PromptUsage{
		InputTokens: 100, OutputTokens: 50,
	}}, false); err != nil {
		t.Fatal(err)
	}
	a := &Agent{
		ResolveModel: func(raw string) (string, string) {
			if raw == "gemini-pro-orchestrator-neon" {
				return "google", "gemini-4-neon"
			}
			return "", raw
		},
	}
	got := a.Meter().Line(bytes.TrimSpace(buf.Bytes()))
	if len(got) != 1 || got[0].Provider != "google" || got[0].Model != "gemini-4-neon" {
		t.Fatalf("resolved usage = %+v", got)
	}
}

func TestStopUsageMatchesMeter(t *testing.T) {
	meter := (&Agent{}).Meter()
	cases := []struct {
		name    string
		usage   acp.PromptUsage
		wantOut int64
	}{
		{
			name:    "separate thought tokens",
			usage:   acp.PromptUsage{InputTokens: 1000, CachedReadTokens: 200, CachedWriteTokens: 50, OutputTokens: 200, ThoughtTokens: 800, TotalTokens: 2250},
			wantOut: 1000,
		},
		{
			name:    "thought tokens included in output",
			usage:   acp.PromptUsage{InputTokens: 1000, OutputTokens: 1000, ThoughtTokens: 800, TotalTokens: 2000},
			wantOut: 1000,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			r := newRecorder(&Agent{}, &buf, nil)
			if err := r.stop(acp.PromptResponse{StopReason: acp.StopEndTurn, Usage: &tc.usage}, false); err != nil {
				t.Fatal(err)
			}
			raw := bytes.TrimSpace(buf.Bytes())
			metered := meter.Line(raw)
			items, err := ProjectLine(raw)
			if err != nil {
				t.Fatal(err)
			}
			if len(metered) != 1 || len(items) != 1 || items[0].GetUsage() == nil {
				t.Fatalf("metered=%+v items=%+v", metered, items)
			}
			got := items[0].GetUsage()
			if got.Output != tc.wantOut || got.Output != metered[0].Tokens.Output {
				t.Fatalf("session output=%d ledger output=%d want=%d", got.Output, metered[0].Tokens.Output, tc.wantOut)
			}
			if got.Input != metered[0].Tokens.Input ||
				got.CacheRead != metered[0].Tokens.CacheRead ||
				got.CacheWrite != metered[0].Tokens.CacheWrite {
				t.Fatalf("session usage=%+v ledger tokens=%+v", got, metered[0].Tokens)
			}
		})
	}
}
