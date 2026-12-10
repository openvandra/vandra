package agentcatalog

import (
	"path/filepath"
	"strings"
)

// The directories each method puts programs in, beyond the search paths.
// "~" is the home directory and "$NAME" an environment variable; one
// naming a variable that is not set is left out.
var (
	nativeDirs = map[string]map[string][]string{
		"claude":  {"darwin": {"~/.local/bin"}, "linux": {"~/.local/bin"}, "windows": {"~/.local/bin"}},
		"codex":   {"darwin": {"~/.local/bin"}, "linux": {"~/.local/bin"}, "windows": {"$LOCALAPPDATA/Programs/OpenAI/Codex/bin"}},
		"agy-acp": {"darwin": {"~/.local/bin"}, "linux": {"~/.local/bin"}, "windows": {"$LOCALAPPDATA/agy/bin"}},
		"agy":     {"darwin": {"~/.local/bin"}, "linux": {"~/.local/bin"}, "windows": {"$LOCALAPPDATA/agy/bin"}},
		"omp":     {"darwin": {"~/.local/bin"}, "linux": {"~/.local/bin"}, "windows": {"$LOCALAPPDATA/omp"}},
	}
	// nativeTargets are where a native installer keeps the program its
	// link on the search path leads to, for one whose link may be in any
	// of several directories: pi's installer links the first suitable of
	// ~/.local/bin, ~/bin and others to its launcher. They are matched,
	// never searched, so the program is not found twice.
	nativeTargets = map[string]map[string][]string{
		"pi": {"darwin": {"~/.pi/agent/bin", "$PI_CODING_AGENT_DIR/bin"}, "linux": {"~/.pi/agent/bin", "$PI_CODING_AGENT_DIR/bin"}},
	}
	// nativeSelects are the files, beside the program a native installer
	// keeps, that choose what it runs: pi's launcher runs the release its
	// install's current-version names, which "pi update" rewrites.
	nativeSelects = map[string][]string{
		"pi": {"../install/current-version"},
	}
	npmDirs = map[string][]string{
		"darwin":  {"/opt/homebrew/bin", "/usr/local/bin", "~/.local/bin", "~/.npm-global/bin"},
		"linux":   {"/usr/local/bin", "/usr/bin", "~/.local/bin", "~/.npm-global/bin"},
		"windows": {"$APPDATA/npm"},
	}
	brewDirs = map[string][]string{
		"darwin": {"/opt/homebrew/bin", "/usr/local/bin"},
		"linux":  {"/home/linuxbrew/.linuxbrew/bin", "~/.linuxbrew/bin"},
	}
	bunDirs = []string{"$BUN_INSTALL/bin", "~/.bun/bin"}
)

// Dirs are the directories r's methods on goos put its programs in, for
// finding them beyond the search paths, each once and in the order of
// its methods.
func (r Recipe) Dirs(goos, home string, getenv func(string) string) []string {
	var out []string
	seen := map[string]bool{}
	for _, m := range r.Methods {
		if !m.On(goos) {
			continue
		}
		var dirs []string
		switch m.Method {
		case native:
			dirs = nativeDirs[r.ID][goos]
		case npm:
			dirs = npmDirs[goos]
		case homebrew:
			dirs = brewDirs[goos]
		case bun:
			dirs = bunDirs
		}
		for _, d := range dirs {
			if d = expandDir(d, home, getenv); d != "" && !seen[d] {
				seen[d] = true
				out = append(out, d)
			}
		}
	}
	return out
}

// NPMDirs are the directories npm's global installs put programs in on
// goos, npm's own among them.
func NPMDirs(goos, home string, getenv func(string) string) []string {
	var out []string
	for _, d := range npmDirs[goos] {
		if d = expandDir(d, home, getenv); d != "" {
			out = append(out, d)
		}
	}
	return out
}

// Native are the file patterns r's native installer on goos puts its
// programs or their targets at, for recognizing a native installation.
func (r Recipe) Native(goos, home string, getenv func(string) string) []string {
	hasNative := false
	for _, m := range r.Methods {
		if m.Method == native && m.On(goos) {
			hasNative = true
			break
		}
	}
	if !hasNative {
		return nil
	}
	var out []string
	seen := map[string]bool{}
	for _, d := range with(nativeDirs[r.ID][goos], nativeTargets[r.ID][goos]...) {
		dir := expandDir(d, home, getenv)
		if dir == "" {
			continue
		}
		for _, name := range r.Names {
			if goos == "windows" && filepath.Ext(name) == "" {
				name += ".exe"
			}
			p := filepath.Join(dir, name)
			if !seen[p] {
				seen[p] = true
				out = append(out, p)
			}
		}
	}
	return out
}

func expandDir(d, home string, getenv func(string) string) string {
	switch {
	case strings.HasPrefix(d, "~/"):
		if home == "" {
			return ""
		}
		d = filepath.Join(home, d[2:])
	case strings.HasPrefix(d, "$"):
		name, rest, _ := strings.Cut(d[1:], "/")
		base := getenv(name)
		if base == "" {
			return ""
		}
		d = filepath.Join(base, rest)
	}
	return filepath.FromSlash(d)
}

// Selects are the files, relative to the directory of the program r's
// native installer keeps, that choose what it runs.
func (r Recipe) Selects() []string { return nativeSelects[r.ID] }
