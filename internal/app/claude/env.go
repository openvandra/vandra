package claude

import "strings"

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

// childEnv is env without what a parent Claude Code set.
func childEnv(env []string) []string {
	out := make([]string, 0, len(env))
	for _, e := range env {
		if k, _, _ := strings.Cut(e, "="); !inherited[k] {
			out = append(out, e)
		}
	}
	return out
}
