package claude

import (
	"context"
	"slices"
	"strconv"
	"strings"

	"github.com/openvandra/vandra/internal/app"
)

func (*Agent) SupportsIdleCompact() {}

// Claude Code caps this window at the model limit. Keep its own emergency
// compaction for long turns, independent of the Node's idle threshold.
func compactFallback(s app.SessionRef) map[string]string {
	if !s.IdleCompact {
		return nil
	}
	window := int64(1_000_000)
	env := map[string]string{
		"CLAUDE_AUTOCOMPACT_PCT_OVERRIDE": "100",
		"DISABLE_AUTO_COMPACT":            "0",
		"DISABLE_COMPACT":                 "0",
	}
	if p := s.Provider; p != nil && p.ContextWindow > 0 {
		window = min(window, p.ContextWindow)
		env["CLAUDE_CODE_MAX_CONTEXT_TOKENS"] = strconv.FormatInt(p.ContextWindow, 10)
	}
	env["CLAUDE_CODE_AUTO_COMPACT_WINDOW"] = strconv.FormatInt(window, 10)
	return env
}

// Supply the same overrides at startup and in --settings, so neither
// inherited variables nor a project's settings lower the safety window.
func compactEnv(env []string, fallback map[string]string) []string {
	if len(fallback) == 0 {
		return env
	}
	env = slices.DeleteFunc(env, func(entry string) bool {
		key, _, _ := strings.Cut(entry, "=")
		_, ok := fallback[strings.ToUpper(key)]
		return ok
	})
	for key, value := range fallback {
		env = append(env, key+"="+value)
	}
	return env
}

// Compact runs Claude Code's context compaction command as a turn.
func (a *Agent) Compact(ctx context.Context, s app.SessionRef, out app.Output) error {
	return a.CompactWithInstructions(ctx, s, out, "")
}

func (a *Agent) CompactWithInstructions(ctx context.Context, s app.SessionRef, out app.Output, instructions string) error {
	text := "/compact"
	if instructions != "" {
		text += " " + instructions
	}
	return a.turn(ctx, s, app.Prompt{Text: text}, out, false)
}
