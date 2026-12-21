package app

import (
	"os"
	"path/filepath"
	"strings"
)

func resolveCanonical(path string) string {
	clean := filepath.Clean(path)
	if r, err := filepath.EvalSymlinks(clean); err == nil {
		return filepath.Clean(r)
	}
	dir := filepath.Dir(clean)
	if dir != clean {
		if r, err := filepath.EvalSymlinks(dir); err == nil {
			return filepath.Join(filepath.Clean(r), filepath.Base(clean))
		}
	}
	return clean
}

type pathFilter func(path, real string) bool

// Resolve protected roots once per request, including for directory listings.
// Opening a blob builds a fresh filter in case a link has changed.
func newPathFilter(a *App) pathFilter {
	var always, prefixes []string
	add := func(p string) {
		if p != "" {
			p = filepath.Clean(p)
			always = append(always, strings.ToLower(p))
			if real := resolveCanonical(p); real != p {
				always = append(always, strings.ToLower(real))
			}
		}
	}
	addPrefix := func(dir, name string) {
		add(filepath.Join(dir, name))
		for _, base := range []string{dir, resolveCanonical(dir)} {
			prefixes = append(prefixes, strings.ToLower(filepath.Join(base, name)))
		}
	}
	var home, stateRoot string
	if a != nil {
		add(a.Secrets)
		add(a.CloudflareFile)
		add(a.VoiceFile)
		add(a.Browser)
		add(a.TerminalHolds)
		add(a.BridgesAddr)
		home = a.Home
		if a.StateDir != "" {
			stateRoot = resolveCanonical(a.StateDir)
		}
	}
	// The default config directory can also be the active state directory.
	// Apply its workspace exceptions below, keeping other config roots private.
	addConfig := func(dir string) {
		root := resolveCanonical(filepath.Join(dir, "vandra"))
		if root != stateRoot {
			add(filepath.Join(dir, "vandra"))
		}
	}
	if home == "" {
		if h, err := os.UserHomeDir(); err == nil {
			home = h
		}
	}
	addUserConfig := func(dir string) {
		addConfig(dir)
		for _, name := range []string{
			"gh", "gemini", "omp", "opencode", "notes-app", "cloudflare", "sops",
			"google-chrome", "chromium", "microsoft-edge", "BraveSoftware", "vivaldi",
			"opera", "mozilla", "fish/fish_history", "nushell/history.txt", "nushell/history.sqlite3",
		} {
			add(filepath.Join(dir, name))
		}
	}
	addUserData := func(dir string) {
		for _, name := range []string{"vandra", "opencode", "fish/fish_history", "powershell/PSReadLine"} {
			add(filepath.Join(dir, name))
		}
	}
	if home != "" {
		home = resolveCanonical(home)
		addUserConfig(filepath.Join(home, ".config"))
		addUserData(filepath.Join(home, ".local", "share"))
		for _, name := range []string{
			".ssh", ".gnupg", ".aws", ".netrc", ".git-credentials", ".kube", ".docker",
			".npmrc", ".pypirc", ".claude", ".claude.json", ".codex", ".pi", ".gemini", ".omp",
			".local/state/vandra", ".ci-runner-svc", ".zsh_sessions", ".bash_sessions",
			".mozilla", "Library/Keychains", "Library/Safari", "Library/Containers/com.apple.Safari",
			"Library/Group Containers/group.com.apple.Safari",
			"AppData/Roaming/Mozilla/Firefox", "AppData/Roaming/Microsoft/Windows/PowerShell/PSReadLine",
		} {
			add(filepath.Join(home, name))
		}
		for _, prefix := range []string{
			".ci-runner", ".zsh_history", ".zhistory", ".bash_history", ".sh_history",
			".ksh_history", ".history", ".csh_history", ".tcsh_history", ".ash_history",
			".mksh_history", ".zsh/history", ".histfile", ".local/state/bash/history", ".local/state/zsh/history",
		} {
			addPrefix(home, prefix)
		}
		for _, base := range []string{"Library/Application Support", "AppData/Local"} {
			dir := filepath.Join(home, base)
			for _, name := range []string{
				"Chromium", "Firefox", "BraveSoftware", "Vivaldi", "com.operasoftware.Opera",
				"Arc", "Zen", "Waterfox", "nushell/history.txt", "nushell/history.sqlite3",
			} {
				add(filepath.Join(dir, name))
			}
			addPrefix(dir, "Google/Chrome")
			addPrefix(dir, "Microsoft Edge")
			addPrefix(dir, "Microsoft/Edge")
		}
	}
	if cfgDir, err := os.UserConfigDir(); err == nil && cfgDir != "" {
		addConfig(cfgDir)
	}
	if dir := os.Getenv("CLAUDE_CONFIG_DIR"); dir != "" {
		add(dir)
		add(dir + ".json")
	}
	add(os.Getenv("CODEX_HOME"))
	add(os.Getenv("PI_CODING_AGENT_DIR"))
	if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" {
		addUserConfig(xdg)
	}
	if xdg := os.Getenv("XDG_DATA_HOME"); xdg != "" {
		addUserData(xdg)
	}
	if xdg := os.Getenv("XDG_STATE_HOME"); xdg != "" {
		add(filepath.Join(xdg, "vandra"))
	}
	return func(path, real string) bool {
		// Check both spellings: a protected name may itself be a symlink.
		for _, candidate := range []string{path, real} {
			folded := strings.ToLower(filepath.Clean(candidate))
			for _, root := range always {
				if within(root, folded) {
					return true
				}
			}
			for _, prefix := range prefixes {
				if strings.HasPrefix(folded, prefix) {
					return true
				}
			}
		}
		if stateRoot == "" || !within(strings.ToLower(stateRoot), strings.ToLower(real)) {
			return false
		}
		for _, dir := range []string{a.Scratch, a.Worktrees} {
			if dir != "" && within(resolveCanonical(dir), real) {
				return false
			}
		}
		return true
	}
}
