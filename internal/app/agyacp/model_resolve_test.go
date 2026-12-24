package agyacp

import "testing"

func TestResolveModel(t *testing.T) {
	cases := []struct {
		raw          string
		wantProvider string
		wantModel    string
	}{
		{"gemini-4-neon", "google", "gemini-4-neon"},
		{"claude-opus-5-5", "anthropic", "claude-opus-5-5"},
		{"gemini-4-carbon-high", "google", "gemini-4-carbon"},
		{"claude-opus-4-6-xhigh", "anthropic", "claude-opus-4-6"},
		{"claude-opus-4.6", "anthropic", "claude-opus-4-6"},
		{"gemini-pro-orchestrator", "google", "gemini-4-carbon"},
		{"gemini-pro-orchestrator-carbon", "google", "gemini-4-carbon"},
		{"gemini-pro-orchestrator-argon", "google", "gemini-4-argon"},
		{"gemini-pro-orchestrator-g1-pro", "google", "gemini-4-argon"},
		{"gemini-pro-orchestrator-neon", "google", "gemini-4-neon"},
		{"gemini-pro-orchestrator-neon-high", "google", "gemini-4-neon"},
		{"gemini-flash-worker-agy", "google", "gemini-4-hydrogen"},
		{"Orchestrator (Neon)", "google", "gemini-4-neon"},
		{"Gemini Neon (High)", "google", "gemini-4-neon"},
		{"agy-cli/gemini-4-hydrogen-low", "google", "gemini-4-hydrogen"},
		{"unknown-custom-model", "", "unknown-custom-model"},
	}
	for _, tc := range cases {
		p, m := ResolveModel(tc.raw)
		if p != tc.wantProvider || m != tc.wantModel {
			t.Errorf("ResolveModel(%q) = (%q, %q), want (%q, %q)", tc.raw, p, m, tc.wantProvider, tc.wantModel)
		}
	}
}
