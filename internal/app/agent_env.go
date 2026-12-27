package app

import (
	"net/url"
	"os"
	"slices"
	"strings"
)

func sessionMarker(key string) bool {
	switch key {
	case "CLAUDECODE", "CLAUDE_PID", "CLAUDE_EFFORT", "CLAUDE_CODE_SESSION_ID",
		"CLAUDE_CODE_SESSION_ATTENDED", "CLAUDE_CODE_ENTRYPOINT", "CLAUDE_CODE_EXECPATH", "CLAUDE_CODE_SSE_PORT",
		"CODEX_THREAD_ID", "CODEX_SESSION_ID", "CODEX_TOOL_CALL_ID", "CODEX_CI",
		"GEMINI_CLI_SESSION_ID", "GEMINI_SESSION_ID":
		return true
	}
	return strings.HasPrefix(key, "CLAUDE_CODE_CHILD_") || strings.HasPrefix(key, "CLAUDE_CODE_MESSAGING_") ||
		strings.HasPrefix(key, "CODEX_SANDBOX") || strings.HasPrefix(key, "VANDRA_BRIDGE_")
}

// AgentParent also recognizes a loopback bridge without session markers.
func AgentParent(env []string) bool {
	for _, entry := range env {
		key, value, _ := strings.Cut(entry, "=")
		key = strings.ToUpper(key)
		if sessionMarker(key) {
			return true
		}
		if key == "ANTHROPIC_BASE_URL" {
			u, err := url.Parse(value)
			if err == nil && u.Hostname() == "127.0.0.1" && strings.HasPrefix(u.Path, "/bridges/") {
				return true
			}
		}
	}
	return false
}

// Session shells can export the parent's provider, model and sign-in choices.
// User preferences such as telemetry opt-outs and shell paths survive either way.
func sessionSetting(key string) bool {
	switch key {
	case "CLAUDE_CONFIG_DIR", "CLAUDE_CODE_SUBAGENT_MODEL", "CLAUDE_CODE_AUTO_COMPACT_WINDOW", "CLAUDE_CODE_MAX_CONTEXT_TOKENS", "CLAUDE_CODE_DISABLE_1M_CONTEXT",
		"CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_VERTEX", "CLAUDE_CODE_USE_FOUNDRY", "CLAUDE_CODE_OAUTH_TOKEN_FILE_DESCRIPTOR",
		"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_BASE_URL", "ANTHROPIC_CUSTOM_HEADERS", "ANTHROPIC_SMALL_FAST_MODEL",
		"CODEX_HOME", "CODEX_API_KEY", "CODEX_BASE_URL", "CODEX_MODEL", "CODEX_VERSION",
		"OPENAI_API_KEY", "OPENAI_BASE_URL", "OPENAI_API_BASE", "OPENAI_ORG_ID", "OPENAI_PROJECT_ID", "OPENAI_MODEL",
		"GEMINI_API_KEY", "GEMINI_MODEL", "GEMINI_BASE_URL", "GOOGLE_GEMINI_BASE_URL", "GOOGLE_API_KEY", "GOOGLE_GENAI_USE_VERTEXAI":
		return true
	}
	return strings.HasPrefix(key, "ANTHROPIC_MODEL") || strings.HasPrefix(key, "ANTHROPIC_DEFAULT_") ||
		strings.HasPrefix(key, "ANTHROPIC_VERTEX_") || strings.HasPrefix(key, "ANTHROPIC_FOUNDRY_")
}

// NativeSignIn holds only a native sign-in outside the general child environment.
type NativeSignIn struct{ claudeOAuth string }

const claudeOAuth = "CLAUDE_CODE_OAUTH_TOKEN"

func (s NativeSignIn) Env(plugin string) []string {
	if plugin == "claude" && s.claudeOAuth != "" {
		return []string{claudeOAuth + "=" + s.claudeOAuth}
	}
	return nil
}

func dropAgentEnv(key string, parent bool) bool {
	key = strings.ToUpper(key)
	return sessionMarker(key) || key == claudeOAuth || parent && sessionSetting(key)
}

// ClearAgentEnv runs before discovery or any goroutine can launch a child.
func ClearAgentEnv() NativeSignIn {
	env := os.Environ()
	parent := AgentParent(env)
	var signIn NativeSignIn
	if !parent {
		signIn.claudeOAuth = os.Getenv(claudeOAuth)
	}
	for _, entry := range env {
		key, _, _ := strings.Cut(entry, "=")
		if dropAgentEnv(key, parent) {
			_ = os.Unsetenv(key)
		}
	}
	return signIn
}

// CleanAgentEnv returns a private copy ready for explicit agent settings.
func CleanAgentEnv(env []string) []string {
	parent := AgentParent(env)
	return slices.DeleteFunc(slices.Clone(env), func(entry string) bool {
		key, _, _ := strings.Cut(entry, "=")
		return dropAgentEnv(key, parent)
	})
}
