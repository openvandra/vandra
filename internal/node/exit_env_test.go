package node

import (
	"slices"
	"testing"
)

func TestHostedExitEnvironmentContainsOnlyNativeRuntimeSettings(t *testing.T) {
	keep := []string{
		"HOME=/synthetic/home", "PATH=/synthetic/bin", "USER=synthetic",
		"https_proxy=http://proxy.invalid", "SystemRoot=C:\\Windows",
		"CLAUDE_CODE_OAUTH_TOKEN=synthetic-token",
	}
	strip := []string{
		"AWS_SECRET_ACCESS_KEY=synthetic", "GOOGLE_APPLICATION_CREDENTIALS=/synthetic/google.json",
		"ANTHROPIC_FOUNDRY_API_KEY=synthetic", "ANTHROPIC_API_KEY=synthetic",
		"ANTHROPIC_BASE_URL=https://relay.invalid", "anthropic_auth_token=synthetic",
		"ANTHROPIC_MODEL=other", "ANTHROPIC_DEFAULT_OPUS_MODEL=other", "ANTHROPIC_SMALL_FAST_MODEL=other",
		"CLAUDE_CODE_SUBAGENT_MODEL=other", "CLAUDE_CONFIG_DIR=/synthetic/claude",
		"CLAUDECODE=1", "CLAUDE_CODE_SESSION_ID=parent", "CLAUDE_CODE_CHILD_NOTES_DIR=/parent",
		"OPENAI_API_KEY=synthetic", "CODEX_API_KEY=synthetic", "CODEX_HOME=/synthetic/codex",
		"openai_base_url=synthetic", "CODEX_THREAD_ID=parent", "GEMINI_API_KEY=synthetic",
		"VANDRA_NETWORK_KEY=synthetic", "VANDRA_SYNTHETIC_SECRET=synthetic", "UNRELATED_CONFIG=synthetic",
	}
	if got := hostedExitEnv(slices.Concat(keep, strip), []string{"ANTHROPIC_API_KEY=synthetic"}); !slices.Equal(got, keep) {
		t.Fatalf("unexpected inherited names: %d", len(got))
	}
}
