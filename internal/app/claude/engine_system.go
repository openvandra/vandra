package claude

import "strings"

// Claude Code opens its system prompt with a billing header and a line
// saying what it is, both its own: answering a Claude Code, the engine's
// Claude Code says them itself, and the caller's are taken off what it is
// given, so that the model reads them once.
const (
	billingHeader = "x-anthropic-billing-header:"
	// agentLine is a Claude Code's printing with its own system prompt;
	// sdkLine one's with a prompt appended to it, as the caller's may be.
	agentLine = "You are a Claude agent, built on Anthropic's Claude Agent SDK."
	sdkLine   = "You are Claude Code, Anthropic's official CLI for Claude, running within the Claude Agent SDK."
)

// engineSystem splits a requester's system prompt, its blocks joined by
// blank lines, into what the engine's Claude Code is to be given and
// whether that is to be appended, so that it opens with the same line as
// the caller's.
func engineSystem(system string) (body string, appended bool) {
	rest := system
	if strings.HasPrefix(rest, billingHeader) {
		_, after, ok := strings.Cut(rest, "\n\n")
		if !ok {
			return "", false
		}
		rest = after
	}
	for _, line := range []string{agentLine, sdkLine} {
		if after, ok := strings.CutPrefix(rest, line); ok && (after == "" || strings.HasPrefix(after, "\n\n")) {
			return strings.TrimPrefix(after, "\n\n"), line == sdkLine
		}
	}
	return system, false
}
