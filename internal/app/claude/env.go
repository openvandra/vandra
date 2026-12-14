package claude

import (
	"net/url"
	"slices"
	"strings"
)

// inherited is what Claude Code sets in the shells it runs. A Node started
// from one must not hand it on: each session would join that Claude Code's
// session, its messaging socket and its IDE.
var inherited = map[string]bool{
	"CLAUDECODE":                   true,
	"CLAUDE_PID":                   true,
	"CLAUDE_EFFORT":                true,
	"CLAUDE_CODE_ENTRYPOINT":       true,
	"CLAUDE_CODE_EXECPATH":         true,
	"CLAUDE_CODE_SESSION_ID":       true,
	"CLAUDE_CODE_CHILD_SESSION":    true,
	"CLAUDE_CODE_SESSION_ATTENDED": true,
	"CLAUDE_CODE_MESSAGING_SOCKET": true,
	"CLAUDE_CODE_MESSAGING_TOKEN":  true,
	"CLAUDE_CODE_SSE_PORT":         true,
}

// A Node launched inside a bridged Claude session must not reuse its
// loopback endpoint, sign-in, literal aliases or context limits.
func childEnv(env []string) []string {
	bridged := slices.ContainsFunc(env, func(entry string) bool {
		key, value, _ := strings.Cut(entry, "=")
		if !strings.EqualFold(key, "ANTHROPIC_BASE_URL") {
			return false
		}
		u, err := url.Parse(value)
		return err == nil && u.Hostname() == "127.0.0.1" && strings.HasPrefix(u.Path, "/bridges/")
	})
	out := make([]string, 0, len(env))
	for _, e := range env {
		k, _, _ := strings.Cut(e, "=")
		k = strings.ToUpper(k)
		if !inherited[k] && (!bridged || !bridgeSetting(k)) {
			out = append(out, e)
		}
	}
	return out
}

func bridgeSetting(key string) bool {
	if slices.Contains(authVars, key) || key == "CLAUDE_CODE_AUTO_COMPACT_WINDOW" || key == "CLAUDE_CODE_MAX_CONTEXT_TOKENS" {
		return true
	}
	for _, entry := range pickedVars {
		name, _, _ := strings.Cut(entry, "=")
		if key == name {
			return true
		}
	}
	return false
}
