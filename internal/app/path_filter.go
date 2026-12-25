package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
)

const (
	privatePathsFileName = "private-paths.json"
	maxPrivatePathsFile  = 64 << 10
	maxPrivatePathRules  = 256
)

type localPrivatePaths struct {
	ConfigNames []string `json:"config_names"`
	Paths       []string `json:"paths"`
	Prefixes    []string `json:"prefixes"`
}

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

func loadLocalPrivatePaths(path string) (localPrivatePaths, error) {
	if path == "" {
		return localPrivatePaths{}, nil
	}
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return localPrivatePaths{}, nil
	}
	if err != nil {
		return localPrivatePaths{}, err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return localPrivatePaths{}, err
	}
	if !info.Mode().IsRegular() {
		return localPrivatePaths{}, errors.New("private paths config must be a regular file")
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxPrivatePathsFile+1))
	if err != nil {
		return localPrivatePaths{}, err
	}
	if len(raw) > maxPrivatePathsFile {
		return localPrivatePaths{}, errors.New("private paths config exceeds size limit")
	}
	var cfg localPrivatePaths
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		return localPrivatePaths{}, err
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return localPrivatePaths{}, errors.New("private paths config has trailing data")
	}
	if len(cfg.ConfigNames)+len(cfg.Paths)+len(cfg.Prefixes) > maxPrivatePathRules {
		return localPrivatePaths{}, errors.New("private paths config exceeds rule limit")
	}
	return cfg, nil
}

func hasTraversalSegment(rel string) bool {
	for seg := range strings.FieldsFuncSeq(rel, func(r rune) bool { return r == '/' || r == '\\' }) {
		if seg == ".." {
			return true
		}
	}
	return false
}

func validateConfigName(name string) (string, error) {
	if name == "" || strings.TrimSpace(name) != name || strings.ContainsRune(name, 0) {
		return "", fmt.Errorf("invalid config_names entry %q", name)
	}
	if strings.HasPrefix(name, "~") || strings.HasPrefix(name, "/") || strings.HasPrefix(name, `\`) || filepath.IsAbs(name) {
		return "", fmt.Errorf("config_names entry must be relative: %q", name)
	}
	if hasTraversalSegment(name) {
		return "", fmt.Errorf("config_names entry must not traverse parents: %q", name)
	}
	clean := filepath.Clean(filepath.FromSlash(name))
	if clean == "." || clean == "" || filepath.IsAbs(clean) || hasTraversalSegment(clean) {
		return "", fmt.Errorf("invalid config_names entry %q", name)
	}
	return clean, nil
}

func expandConfiguredPath(home, raw string) (string, error) {
	if raw == "" || strings.TrimSpace(raw) != raw || strings.ContainsRune(raw, 0) {
		return "", fmt.Errorf("invalid path entry %q", raw)
	}
	if strings.HasPrefix(raw, "~/") || strings.HasPrefix(raw, `~\`) {
		if home == "" {
			return "", fmt.Errorf("cannot expand home-relative entry without home directory: %q", raw)
		}
		rel := raw[2:]
		if rel == "" || hasTraversalSegment(rel) {
			return "", fmt.Errorf("invalid home-relative entry %q", raw)
		}
		cleanRel := filepath.Clean(filepath.FromSlash(rel))
		if cleanRel == "." || cleanRel == "" || filepath.IsAbs(cleanRel) || hasTraversalSegment(cleanRel) {
			return "", fmt.Errorf("invalid home-relative entry %q", raw)
		}
		return filepath.Join(home, cleanRel), nil
	}
	if !filepath.IsAbs(raw) {
		return "", fmt.Errorf("path entry must be absolute or start with ~/: %q", raw)
	}
	return filepath.Clean(raw), nil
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
	var home, stateRoot, privatePathsFile string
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
		privatePathsFile = a.PrivatePathsFile
		if privatePathsFile == "" && a.StateDir != "" {
			privatePathsFile = filepath.Join(a.StateDir, privatePathsFileName)
		}
		add(privatePathsFile)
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
	if home != "" {
		home = resolveCanonical(home)
	}
	localCfg, err := loadLocalPrivatePaths(privatePathsFile)
	if err != nil {
		slog.Warn("private path filter config invalid; blocking file.read", "path", privatePathsFile, "err", err)
		return func(string, string) bool { return true }
	}
	extraConfigNames := make([]string, 0, len(localCfg.ConfigNames))
	for _, raw := range localCfg.ConfigNames {
		name, err := validateConfigName(raw)
		if err != nil {
			slog.Warn("private path filter config invalid; blocking file.read", "path", privatePathsFile, "err", err)
			return func(string, string) bool { return true }
		}
		extraConfigNames = append(extraConfigNames, name)
	}
	for _, raw := range localCfg.Paths {
		p, err := expandConfiguredPath(home, raw)
		if err != nil {
			slog.Warn("private path filter config invalid; blocking file.read", "path", privatePathsFile, "err", err)
			return func(string, string) bool { return true }
		}
		add(p)
	}
	for _, raw := range localCfg.Prefixes {
		p, err := expandConfiguredPath(home, raw)
		if err != nil || filepath.Dir(p) == p {
			if err == nil {
				err = fmt.Errorf("prefix entry must not be a root path: %q", raw)
			}
			slog.Warn("private path filter config invalid; blocking file.read", "path", privatePathsFile, "err", err)
			return func(string, string) bool { return true }
		}
		addPrefix(filepath.Dir(p), filepath.Base(p))
	}
	addUserConfig := func(dir string) {
		addConfig(dir)
		for _, name := range []string{
			"gh", "gemini", "omp", "opencode", "cloudflare", "sops",
			"google-chrome", "chromium", "microsoft-edge", "BraveSoftware", "vivaldi",
			"opera", "mozilla", "fish/fish_history", "nushell/history.txt", "nushell/history.sqlite3",
		} {
			add(filepath.Join(dir, name))
		}
		for _, name := range extraConfigNames {
			add(filepath.Join(dir, name))
		}
	}
	addUserData := func(dir string) {
		for _, name := range []string{"vandra", "opencode", "fish/fish_history", "powershell/PSReadLine"} {
			add(filepath.Join(dir, name))
		}
	}
	if home != "" {
		addUserConfig(filepath.Join(home, ".config"))
		addUserData(filepath.Join(home, ".local", "share"))
		for _, name := range []string{
			".ssh", ".gnupg", ".aws", ".netrc", ".git-credentials", ".kube", ".docker",
			".npmrc", ".pypirc", ".claude", ".claude.json", ".codex", ".pi", ".gemini", ".omp",
			".local/state/vandra", ".zsh_sessions", ".bash_sessions",
			".mozilla", "Library/Keychains", "Library/Safari", "Library/Containers/com.apple.Safari",
			"Library/Group Containers/group.com.apple.Safari",
			"AppData/Roaming/Mozilla/Firefox", "AppData/Roaming/Microsoft/Windows/PowerShell/PSReadLine",
		} {
			add(filepath.Join(home, name))
		}
		for _, prefix := range []string{
			".zsh_history", ".zhistory", ".bash_history", ".sh_history",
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
