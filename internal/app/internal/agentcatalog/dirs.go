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

// Native are the file patterns r's native installer on goos puts its
// programs at, for recognizing a native installation.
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
	for _, d := range nativeDirs[r.ID][goos] {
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
