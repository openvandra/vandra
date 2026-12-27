package claude

import (
	"context"
	"encoding/json"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/internal/idlecompact"
)

func (*Agent) SupportsIdleCompact() {}

// An older Node sends only the management flag. Preserve its model-level
// fallback when there is no effective threshold to translate.
func compactFallback(s app.SessionRef) map[string]string {
	if !s.IdleCompact {
		return nil
	}
	window := defaultNativeWindow
	if s.IdleCompactThreshold > 0 {
		window = idlecompact.ClaudeWindow(s.IdleCompactThreshold)
	}
	env := map[string]string{
		"CLAUDE_AUTOCOMPACT_PCT_OVERRIDE": "100",
		"DISABLE_AUTO_COMPACT":            "0",
		"DISABLE_COMPACT":                 "0",
	}
	if p := s.Provider; p != nil && p.ContextWindow > 0 {
		window = min(window, p.ContextWindow)
	}
	env[nativeWindow] = strconv.FormatInt(window, 10)
	return env
}

const (
	nativeWindow              = "CLAUDE_CODE_AUTO_COMPACT_WINDOW"
	defaultNativeWindow int64 = 1_000_000
)

// A recognized alias can ignore MAX_CONTEXT_TOKENS. Bound its native
// window too, without changing enablement or the user's percentage.
func unmanagedWindow(capacity int64, env []string, user userSettings, cwd string) string {
	// Unix treats other spellings as unrelated variables. On Windows
	// prefer the canonical name, then a stable order for case variants.
	prefer := func(key, prior string) bool {
		return key == nativeWindow || runtime.GOOS == "windows" &&
			strings.EqualFold(key, nativeWindow) && (prior == "" || key < prior)
	}
	var variable, inherited string
	for _, entry := range env {
		if key, value, _ := strings.Cut(entry, "="); prefer(key, inherited) {
			inherited, variable = key, value
		}
	}
	// Merge each setting from low to high precedence. The effective
	// environment variable overrides the top-level window across scopes.
	var top string
	apply := func(settings userSettings) {
		if len(settings.AutoCompactWindow) != 0 {
			top = windowValue(settings.AutoCompactWindow)
		}
		var match string
		for key := range settings.Env {
			if prefer(key, match) {
				match = key
			}
		}
		if match != "" {
			variable = windowValue(settings.Env[match])
		}
	}
	apply(user)
	if cwd != "" {
		dir := filepath.Join(cwd, ".claude")
		apply(readSettings(filepath.Join(dir, "settings.json")))
		apply(readSettings(filepath.Join(dir, "settings.local.json")))
	}
	for _, value := range []string{variable, top} {
		if n, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64); err == nil && n > 0 {
			return strconv.FormatInt(min(n, capacity), 10)
		}
	}
	return strconv.FormatInt(capacity, 10)
}

func windowValue(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var n int64
	if json.Unmarshal(raw, &n) == nil {
		return strconv.FormatInt(n, 10)
	}
	return ""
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
