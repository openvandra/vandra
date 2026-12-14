package app

import (
	"net/url"
	"os"
	"slices"
	"strings"
)

func agentHostVariable(key string) bool {
	key = strings.ToUpper(key)
	switch key {
	case "CLAUDECODE", "DISABLE_TELEMETRY", "DISABLE_AUTO_COMPACT", "ENABLE_CLAUDEAI_MCP_SERVERS",
		"ENABLE_TOOL_SEARCH", "MAX_MCP_OUTPUT_TOKENS", "GOOGLE_API_KEY", "GOOGLE_GENAI_USE_VERTEXAI":
		return true
	}
	for _, prefix := range []string{"ANTHROPIC_", "CLAUDE_", "OPENAI_", "CODEX_", "GEMINI_", "GOOGLE_GEMINI_", "VANDRA_BRIDGE_"} {
		if strings.HasPrefix(key, prefix) {
			return true
		}
	}
	return false
}

// ClaudeParent recognizes a parent session even with a non-loopback endpoint.
func ClaudeParent(env []string) bool {
	for _, entry := range env {
		key, value, _ := strings.Cut(entry, "=")
		switch strings.ToUpper(key) {
		case "CLAUDECODE", "CLAUDE_CODE_SESSION_ID", "CLAUDE_CODE_ENTRYPOINT":
			return true
		case "ANTHROPIC_BASE_URL":
			u, err := url.Parse(value)
			if err == nil && u.Hostname() == "127.0.0.1" && strings.HasPrefix(u.Path, "/bridges/") {
				return true
			}
		}
	}
	return false
}

// NativeSignIn holds only a native sign-in outside the general child environment.
type NativeSignIn struct{ claudeOAuth string }

func (s NativeSignIn) Env(plugin string) []string {
	if plugin == "claude" && s.claudeOAuth != "" {
		return []string{"CLAUDE_CODE_OAUTH_TOKEN=" + s.claudeOAuth}
	}
	return nil
}

// ClearAgentEnv runs before discovery or any goroutine can launch a child, including
// commands that inherit the process environment implicitly.
func ClearAgentEnv() NativeSignIn {
	env := os.Environ()
	var signIn NativeSignIn
	if !ClaudeParent(env) {
		signIn.claudeOAuth = os.Getenv("CLAUDE_CODE_OAUTH_TOKEN")
	}
	for _, entry := range env {
		key, _, _ := strings.Cut(entry, "=")
		if agentHostVariable(key) {
			_ = os.Unsetenv(key)
		}
	}
	return signIn
}

// CleanAgentEnv returns a private copy ready for explicit agent settings.
func CleanAgentEnv(env []string) []string {
	return slices.DeleteFunc(slices.Clone(env), func(entry string) bool {
		key, _, _ := strings.Cut(entry, "=")
		return agentHostVariable(key)
	})
}
