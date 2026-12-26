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
	"path"
	"path/filepath"
	"runtime"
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

func resolveCanonical(p string) string {
	clean := filepath.Clean(p)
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

func loadLocalPrivatePaths(cfgPath string) (localPrivatePaths, error) {
	if cfgPath == "" {
		return localPrivatePaths{}, nil
	}
	// Only a genuinely absent entry (Lstat ErrNotExist) means unconfigured;
	// broken symlinks and other stat errors fail closed.
	if _, err := os.Lstat(cfgPath); errors.Is(err, fs.ErrNotExist) {
		return localPrivatePaths{}, nil
	} else if err != nil {
		return localPrivatePaths{}, err
	}
	f, _, err := openRegular(cfgPath)
	if err != nil {
		return localPrivatePaths{}, err
	}
	defer func() { _ = f.Close() }()
	raw, err := io.ReadAll(io.LimitReader(f, maxPrivatePathsFile+1))
	if err != nil {
		return localPrivatePaths{}, err
	}
	if len(raw) > maxPrivatePathsFile {
		return localPrivatePaths{}, errors.New("private paths config exceeds size limit")
	}
	return parseLocalPrivatePaths(raw)
}

// parseLocalPrivatePaths strictly parses a top-level JSON object whose keys are
// unique and chosen from config_names, paths, and prefixes, with non-null string
// array values and no trailing data.
func parseLocalPrivatePaths(raw []byte) (localPrivatePaths, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	tok, err := dec.Token()
	if err != nil {
		return localPrivatePaths{}, err
	}
	if delim, ok := tok.(json.Delim); !ok || delim != '{' {
		return localPrivatePaths{}, errors.New("private paths config must be a JSON object")
	}
	var cfg localPrivatePaths
	seen := make(map[string]bool, 3)
	total := 0
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return localPrivatePaths{}, err
		}
		key, ok := keyTok.(string)
		if !ok {
			return localPrivatePaths{}, errors.New("private paths config object key must be a string")
		}
		if seen[key] {
			return localPrivatePaths{}, fmt.Errorf("private paths config has duplicate key %q", key)
		}
		seen[key] = true
		var dst *[]string
		switch key {
		case "config_names":
			dst = &cfg.ConfigNames
		case "paths":
			dst = &cfg.Paths
		case "prefixes":
			dst = &cfg.Prefixes
		default:
			return localPrivatePaths{}, fmt.Errorf("private paths config has unknown key %q", key)
		}
		arrTok, err := dec.Token()
		if err != nil {
			return localPrivatePaths{}, err
		}
		if delim, ok := arrTok.(json.Delim); !ok || delim != '[' {
			return localPrivatePaths{}, fmt.Errorf("private paths config key %q must be an array of strings", key)
		}
		for dec.More() {
			valTok, err := dec.Token()
			if err != nil {
				return localPrivatePaths{}, err
			}
			s, ok := valTok.(string)
			if !ok {
				return localPrivatePaths{}, fmt.Errorf("private paths config key %q entries must be strings", key)
			}
			total++
			if total > maxPrivatePathRules {
				return localPrivatePaths{}, errors.New("private paths config exceeds rule limit")
			}
			*dst = append(*dst, s)
		}
		endArr, err := dec.Token()
		if err != nil {
			return localPrivatePaths{}, err
		}
		if delim, ok := endArr.(json.Delim); !ok || delim != ']' {
			return localPrivatePaths{}, errors.New("malformed array in private paths config")
		}
	}
	endObj, err := dec.Token()
	if err != nil {
		return localPrivatePaths{}, err
	}
	if delim, ok := endObj.(json.Delim); !ok || delim != '}' {
		return localPrivatePaths{}, errors.New("malformed object in private paths config")
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return localPrivatePaths{}, errors.New("private paths config has trailing data")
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

func hasWindowsDrivePrefix(s string) bool {
	if len(s) < 2 || s[1] != ':' {
		return false
	}
	c := s[0]
	return (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z')
}

func validateConfigName(name string) (string, error) {
	return validateConfigNameForOS(name, runtime.GOOS == "windows")
}

func validateConfigNameForOS(name string, windows bool) (string, error) {
	if name == "" || strings.TrimSpace(name) != name || strings.ContainsRune(name, 0) {
		return "", fmt.Errorf("invalid config_names entry %q", name)
	}
	if strings.ContainsRune(name, '\\') {
		return "", fmt.Errorf("config_names entry must use forward slashes: %q", name)
	}
	if strings.HasPrefix(name, "~") || strings.HasPrefix(name, "/") || hasWindowsDrivePrefix(name) {
		return "", fmt.Errorf("config_names entry must be relative: %q", name)
	}
	if hasTraversalSegment(name) {
		return "", fmt.Errorf("config_names entry must not traverse parents: %q", name)
	}
	clean := path.Clean(name)
	if clean == "." || clean == "" || strings.HasPrefix(clean, "/") || strings.HasPrefix(clean, "~") || hasWindowsDrivePrefix(clean) || hasTraversalSegment(clean) {
		return "", fmt.Errorf("invalid config_names entry %q", name)
	}
	if windows {
		return strings.ReplaceAll(clean, "/", `\`), nil
	}
	return clean, nil
}

func cleanWindowsAbsolutePath(raw string) (string, error) {
	if hasWindowsDrivePrefix(raw) {
		if len(raw) < 3 || (raw[2] != '\\' && raw[2] != '/') {
			return "", fmt.Errorf("windows path must be drive-rooted: %q", raw)
		}
		rest := strings.ReplaceAll(raw[2:], `\`, "/")
		cleanRest := path.Clean(rest)
		if !strings.HasPrefix(cleanRest, "/") {
			return "", fmt.Errorf("invalid windows path %q", raw)
		}
		return raw[:2] + strings.ReplaceAll(cleanRest, "/", `\`), nil
	}
	norm := strings.ReplaceAll(raw, `\`, "/")
	if !strings.HasPrefix(norm, "//") {
		return "", fmt.Errorf("path entry must be absolute or start with ~/ or ~\\: %q", raw)
	}
	parts := strings.Split(strings.TrimPrefix(norm, "//"), "/")
	if len(parts) < 2 || parts[0] == "" || parts[1] == "" ||
		parts[0] == "." || parts[0] == ".." || parts[0] == "?" ||
		parts[1] == "." || parts[1] == ".." {
		return "", fmt.Errorf("invalid UNC path %q", raw)
	}
	root := `\\` + parts[0] + `\` + parts[1]
	if len(parts) == 2 {
		return root, nil
	}
	rest := path.Clean("/" + strings.Join(parts[2:], "/"))
	if rest == "/" {
		return root, nil
	}
	return root + strings.ReplaceAll(rest, "/", `\`), nil
}

func joinHomeForOS(home, cleanRel string, windows bool) (string, error) {
	if !windows {
		return path.Join(home, cleanRel), nil
	}
	cleanHome, err := cleanWindowsAbsolutePath(home)
	if err != nil {
		return "", err
	}
	rel := strings.ReplaceAll(cleanRel, "/", `\`)
	if strings.HasSuffix(cleanHome, `\`) {
		return cleanHome + rel, nil
	}
	return cleanHome + `\` + rel, nil
}

func expandConfiguredPathForOS(home, raw string, windows bool) (string, error) {
	if raw == "" || strings.TrimSpace(raw) != raw || strings.ContainsRune(raw, 0) {
		return "", fmt.Errorf("invalid path entry %q", raw)
	}
	if !windows && strings.ContainsRune(raw, '\\') {
		return "", fmt.Errorf("backslashes are not allowed in path entry on Unix: %q", raw)
	}
	if strings.HasPrefix(raw, "~") {
		if len(raw) < 3 {
			return "", fmt.Errorf("invalid home-relative entry %q", raw)
		}
		sep := raw[1]
		if sep != '/' && (!windows || sep != '\\') {
			return "", fmt.Errorf("invalid home-relative entry %q", raw)
		}
		rel := raw[2:]
		if rel == "" || strings.HasPrefix(rel, "/") || strings.HasPrefix(rel, `\`) || hasWindowsDrivePrefix(rel) || hasTraversalSegment(rel) {
			return "", fmt.Errorf("invalid home-relative entry %q", raw)
		}
		normRel := strings.ReplaceAll(rel, `\`, "/")
		cleanRel := path.Clean(normRel)
		if cleanRel == "" || cleanRel == "." || strings.HasPrefix(cleanRel, "/") || hasWindowsDrivePrefix(cleanRel) || hasTraversalSegment(cleanRel) {
			return "", fmt.Errorf("invalid home-relative entry %q", raw)
		}
		if home == "" {
			return "", fmt.Errorf("cannot expand home-relative entry without home directory: %q", raw)
		}
		return joinHomeForOS(home, cleanRel, windows)
	}
	if !windows {
		if !strings.HasPrefix(raw, "/") {
			return "", fmt.Errorf("path entry must be absolute or start with ~/: %q", raw)
		}
		return path.Clean(raw), nil
	}
	return cleanWindowsAbsolutePath(raw)
}

func splitPrefixForOS(p string, windows bool) (string, string, bool) {
	if !windows {
		if !strings.HasPrefix(p, "/") || p == "/" {
			return "", "", false
		}
		d, b := path.Split(p)
		if b == "" {
			return "", "", false
		}
		if d != "/" {
			d = strings.TrimSuffix(d, "/")
		}
		return d, b, true
	}
	if hasWindowsDrivePrefix(p) && len(p) >= 3 && p[2] == '\\' {
		root := p[:3]
		rest := p[3:]
		if rest == "" {
			return "", "", false
		}
		if i := strings.LastIndexByte(rest, '\\'); i >= 0 {
			base := rest[i+1:]
			if base == "" {
				return "", "", false
			}
			return root + rest[:i], base, true
		}
		return root, rest, true
	}
	if strings.HasPrefix(p, `\\`) {
		parts := strings.Split(strings.TrimPrefix(p, `\\`), `\`)
		if len(parts) <= 2 || parts[0] == "" || parts[1] == "" {
			return "", "", false
		}
		base := parts[len(parts)-1]
		if base == "" {
			return "", "", false
		}
		return `\\` + strings.Join(parts[:len(parts)-1], `\`), base, true
	}
	return "", "", false
}

var logPrivatePathsWarn = func(cfgPath string, err error) {
	slog.Warn("private path filter config invalid; blocking file.read", "path", cfgPath, "err", err)
}

func (a *App) warnPrivatePaths(cfgPath string, err error) {
	if a == nil {
		logPrivatePathsWarn(cfgPath, err)
		return
	}
	msg := cfgPath + "\x00" + err.Error()
	a.privatePathsWarnMu.Lock()
	same := a.privatePathsLastWarn == msg
	a.privatePathsLastWarn = msg
	a.privatePathsWarnMu.Unlock()
	if !same {
		logPrivatePathsWarn(cfgPath, err)
	}
}

func (a *App) clearPrivatePathsWarn() {
	if a == nil {
		return
	}
	a.privatePathsWarnMu.Lock()
	a.privatePathsLastWarn = ""
	a.privatePathsWarnMu.Unlock()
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
			privatePathsFile = filepath.Join(a.StateDir, privatePathsFileName)
			add(privatePathsFile)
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
	var homes []string
	if home != "" {
		rawHome := filepath.Clean(home)
		homes = append(homes, rawHome)
		if realHome := resolveCanonical(rawHome); realHome != rawHome {
			homes = append(homes, realHome)
		}
	}
	failClosed := func(err error) pathFilter {
		a.warnPrivatePaths(privatePathsFile, err)
		return func(string, string) bool { return true }
	}
	localCfg, err := loadLocalPrivatePaths(privatePathsFile)
	if err != nil {
		return failClosed(err)
	}
	extraConfigNames := make([]string, 0, len(localCfg.ConfigNames))
	for _, raw := range localCfg.ConfigNames {
		name, err := validateConfigName(raw)
		if err != nil {
			return failClosed(err)
		}
		extraConfigNames = append(extraConfigNames, name)
	}
	windows := runtime.GOOS == "windows"
	for _, raw := range localCfg.Paths {
		if strings.HasPrefix(raw, "~") && len(homes) > 0 {
			for _, h := range homes {
				p, err := expandConfiguredPathForOS(h, raw, windows)
				if err != nil {
					return failClosed(err)
				}
				add(p)
			}
			continue
		}
		p, err := expandConfiguredPathForOS("", raw, windows)
		if err != nil {
			return failClosed(err)
		}
		add(p)
	}
	for _, raw := range localCfg.Prefixes {
		if strings.HasPrefix(raw, "~") && len(homes) > 0 {
			for _, h := range homes {
				p, err := expandConfiguredPathForOS(h, raw, windows)
				if err != nil {
					return failClosed(err)
				}
				dir, base, ok := splitPrefixForOS(p, windows)
				if !ok {
					return failClosed(fmt.Errorf("prefix entry must not be a root path: %q", raw))
				}
				addPrefix(dir, base)
			}
			continue
		}
		p, err := expandConfiguredPathForOS("", raw, windows)
		if err != nil {
			return failClosed(err)
		}
		dir, base, ok := splitPrefixForOS(p, windows)
		if !ok {
			return failClosed(fmt.Errorf("prefix entry must not be a root path: %q", raw))
		}
		addPrefix(dir, base)
	}
	a.clearPrivatePathsWarn()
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
	for _, h := range homes {
		addUserConfig(filepath.Join(h, ".config"))
		addUserData(filepath.Join(h, ".local", "share"))
		for _, name := range []string{
			".ssh", ".gnupg", ".aws", ".netrc", ".git-credentials", ".kube", ".docker",
			".npmrc", ".pypirc", ".claude", ".claude.json", ".codex", ".pi", ".gemini", ".omp",
			".local/state/vandra", ".zsh_sessions", ".bash_sessions",
			".mozilla", "Library/Keychains", "Library/Safari", "Library/Containers/com.apple.Safari",
			"Library/Group Containers/group.com.apple.Safari",
			"AppData/Roaming/Mozilla/Firefox", "AppData/Roaming/Microsoft/Windows/PowerShell/PSReadLine",
		} {
			add(filepath.Join(h, name))
		}
		for _, prefix := range []string{
			".zsh_history", ".zhistory", ".bash_history", ".sh_history",
			".ksh_history", ".history", ".csh_history", ".tcsh_history", ".ash_history",
			".mksh_history", ".zsh/history", ".histfile", ".local/state/bash/history", ".local/state/zsh/history",
		} {
			addPrefix(h, prefix)
		}
		for _, base := range []string{"Library/Application Support", "AppData/Local"} {
			dir := filepath.Join(h, base)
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
	return func(p, real string) bool {
		// Check both spellings: a protected name may itself be a symlink.
		for _, candidate := range []string{p, real} {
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
