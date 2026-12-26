package main

import "testing"

func TestGoImportAllowed(t *testing.T) {
	const m = module + "/"
	tests := []struct {
		from, to string
		want     bool
	}{
		{m + "internal/admission", m + "internal/node", false},
		{m + "internal/admission", m + "internal/app", false},
		{m + "internal/provider/endpoint", m + "internal/app/internal/provideregress", false},
		{m + "internal/provider/claudeaccount", m + "internal/app/internal/secretstore", false},
		{m + "internal/provider/bridge", m + "internal/app/internal/lease", false},
		{m + "internal/provider", m + "internal/app", false},
		{m + "internal/app/internal/provideregress", m + "internal/provider", true},
		{m + "internal/node", m + "internal/admission", true},
		{m + "cmd/vandra", m + "internal/admission", true},
		{m + "internal/exit", m + "internal/app", false},
		{m + "internal/app", m + "internal/mcp", true},
		{m + "internal/apiclient", m + "internal/mcp", true},
		{m + "internal/mcp", m + "internal/apppb", false},
		{m + "internal/exit", m + "internal/mcp", false},
		{m + "internal/exit", m + "internal/app/codex", false},
		{m + "internal/exit", m + "internal/bridge", true},
		{m + "internal/exit", m + "internal/apppb", true},
		{m + "internal/app/claude", m + "internal/app", true},
		{m + "internal/app", "github.com/openvandra/keywire/go/state", true},
		{m + "internal/app", m + "internal/apppb", true},

		{m + "internal/app/internal/api", m + "proto", true},
		{m + "internal/app", m + "proto", false},
		{m + "internal/exit", m + "proto", false},
		{m + "internal/mcp", m + "proto", false},

		{m + "internal/app", m + "internal/node", false},
		{m + "internal/app", m + "internal/webui", false},
		{m + "internal/webui", m + "internal/apppb", false},

		{m + "internal/node", m + "internal/app", true},
		{m + "internal/node", m + "internal/webui", true},
		{m + "internal/node", m + "cmd/vandra", false},
		{m + "cmd/vandra", m + "internal/node", true},
	}
	for _, tt := range tests {
		if got := goImportAllowed(tt.from, tt.to); got != tt.want {
			t.Errorf("goImportAllowed(%s, %s) = %v, want %v", tt.from, tt.to, got, tt.want)
		}
	}
}

func TestProtoImportAllowed(t *testing.T) {
	tests := []struct {
		from, to string
		want     bool
	}{
		{"app", "app", true},
		{"node", "app", false},
		{"app", "node", false},
	}
	for _, tt := range tests {
		if got := protoImportAllowed(tt.from, tt.to); got != tt.want {
			t.Errorf("protoImportAllowed(%s, %s) = %v, want %v", tt.from, tt.to, got, tt.want)
		}
	}
}

func TestTSDepAllowed(t *testing.T) {
	tests := []struct {
		from, to string
		want     bool
	}{
		{"apps/web", "packages/app", true},
		{"packages/app", "apps/web", false},
		{"apps/web", "apps/macos", false},
		{"packages/app", "packages/app", false},
	}
	for _, tt := range tests {
		if got := tsDepAllowed(tt.from, tt.to); got != tt.want {
			t.Errorf("tsDepAllowed(%s, %s) = %v, want %v", tt.from, tt.to, got, tt.want)
		}
	}
}
