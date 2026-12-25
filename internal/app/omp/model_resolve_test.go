package omp

import "testing"

func TestResolveModel(t *testing.T) {
	cases := []struct {
		raw          string
		wantProvider string
		wantModel    string
	}{
		{"claude-opus-4-6", "anthropic", "claude-opus-4-6"},
		{"anthropic/claude-opus-4-6", "anthropic", "claude-opus-4-6"},
		{"anthropic/claude-opus-4.6", "anthropic", "claude-opus-4-6"},
		{"openai/gpt-5.4", "openai", "gpt-5.4"},
		{"google/gemini-2.5-pro", "google", "gemini-2.5-pro"},
		{"openrouter/anthropic/claude-sonnet-4-5", "anthropic", "claude-sonnet-4-5"},
		{"openrouter/google/gemini-2.5-pro", "google", "gemini-2.5-pro"},
		{"anthropic/claude-opus-4-6-high", "anthropic", "claude-opus-4-6"},
		{"anthropic/claude-unreleased-custom", "anthropic", "claude-unreleased-custom"},
		{"opaque-local-model", "", "opaque-local-model"},
	}
	for _, tc := range cases {
		p, m := ResolveModel(tc.raw)
		if p != tc.wantProvider || m != tc.wantModel {
			t.Errorf("ResolveModel(%q) = (%q, %q), want (%q, %q)", tc.raw, p, m, tc.wantProvider, tc.wantModel)
		}
	}
}
