package claude

import (
	"slices"
	"testing"

	"github.com/openvandra/vandra/internal/apppb"
)

func TestParentBridgeDoesNotChooseDirectModels(t *testing.T) {
	env := []string{
		"PATH=/bin",
		"ANTHROPIC_MODEL=wrong", "ANTHROPIC_SMALL_FAST_MODEL=wrong", "CLAUDE_CODE_SUBAGENT_MODEL=wrong", "DISABLE_TELEMETRY=1",
		"ANTHROPIC_BASE_URL=http://127.0.0.1:4321/bridges/parent",
		"ANTHROPIC_AUTH_TOKEN=synthetic",
		"ANTHROPIC_DEFAULT_OPUS_MODEL=opus", "anthropic_default_fable_model=fable",
		"CLAUDE_CODE_AUTO_COMPACT_WINDOW=12345", "CLAUDE_CODE_MAX_CONTEXT_TOKENS=12345",
	}
	if !slices.Equal(childEnv(env), []string{"PATH=/bin", "DISABLE_TELEMETRY=1"}) {
		t.Fatal("model discovery inherited the parent bridge")
	}
	account := secretProvider(t, apppb.ProviderKind_PROVIDER_KIND_ACCOUNT, "synthetic-account")
	got, err := providerEnv(env, account)
	if err != nil || !slices.Equal(got, []string{"PATH=/bin", "DISABLE_TELEMETRY=1", "CLAUDE_CODE_OAUTH_TOKEN=synthetic-account"}) {
		t.Fatalf("direct account inherited the parent bridge: %v", err)
	}
}

func TestIndependentModelOverridesSurvive(t *testing.T) {
	for _, base := range []string{"https://relay.example/bridges/team", "http://127.0.0.1:4321/api"} {
		env := []string{"ANTHROPIC_BASE_URL=" + base, "ANTHROPIC_DEFAULT_OPUS_MODEL=custom", "CLAUDE_CODE_MAX_CONTEXT_TOKENS=12345"}
		if !slices.Equal(childEnv(env), env) {
			t.Fatal("discarded an independently configured endpoint")
		}
	}
}
