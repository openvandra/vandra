package node

import (
	"slices"
	"testing"
)

func TestHostedExitEnvironmentContainsOnlyNativeRuntimeSettings(t *testing.T) {
	keep := []string{"AWS_SECRET_ACCESS_KEY=synthetic", "GOOGLE_APPLICATION_CREDENTIALS=/synthetic/google.json", "ANTHROPIC_FOUNDRY_API_KEY=synthetic", "CLAUDE_CODE_OAUTH_TOKEN=synthetic-token", "ANTHROPIC_API_KEY=synthetic", "OPENAI_API_KEY=synthetic", "CODEX_API_KEY=synthetic", "HOME=/synthetic/home", "PATH=/synthetic/bin", "USER=synthetic", "CODEX_HOME=/synthetic/codex", "CLAUDE_CONFIG_DIR=/synthetic/claude", "https_proxy=http://proxy.invalid", "SystemRoot=C:\\Windows"}
	environ := append(slices.Clone(keep), "VANDRA_NETWORK_KEY=synthetic", "VANDRA_SYNTHETIC_SECRET=synthetic", "UNRELATED_CONFIG=synthetic")
	if got := hostedExitEnv(environ); !slices.Equal(got, keep) {
		t.Fatalf("unexpected inherited names: %d", len(got))
	}
}
