package claude

import (
	"slices"
	"strings"

	"github.com/Bowl42/vandra/internal/app"
)

// Keep independently configured settings for direct use of the adapter.
// A shell inside Claude Code may carry a third-party endpoint even without
// a loopback bridge.
func childEnv(env []string) []string {
	if app.ClaudeParent(env) {
		return app.CleanAgentEnv(env)
	}
	return slices.DeleteFunc(slices.Clone(env), func(entry string) bool {
		key, _, _ := strings.Cut(entry, "=")
		switch strings.ToUpper(key) {
		case "CLAUDE_PID", "CLAUDE_EFFORT", "CLAUDE_CODE_EXECPATH", "CLAUDE_CODE_CHILD_SESSION",
			"CLAUDE_CODE_CHILD_NOTES_DIR", "CLAUDE_CODE_SESSION_ATTENDED", "CLAUDE_CODE_MESSAGING_SOCKET",
			"CLAUDE_CODE_MESSAGING_TOKEN", "CLAUDE_CODE_SSE_PORT":
			return true
		}
		return false
	})
}
