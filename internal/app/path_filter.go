package app

import (
	"bytes"
	"context"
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
	return len(s) >= 2 && s[1] == ':' && isDriveLetter(s[0])
}

func isDriveLetter(c byte) bool {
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
	if (strings.EqualFold(parts[0], "localhost") || parts[0] == "127.0.0.1") &&
		len(parts[1]) == 2 && parts[1][1] == '$' && isDriveLetter(parts[1][0]) {
		return cleanWindowsAbsolutePath(parts[1][:1] + ":/" + strings.Join(parts[2:], "/"))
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

// Windows may return an extended name for a resolved home. This conversion
// is for filesystem results only. Device paths in user rules stay invalid.
func windowsFilesystemPath(p string) string {
	if rest, ok := strings.CutPrefix(p, `\\?\`); ok {
		if hasWindowsDrivePrefix(rest) {
			return rest
		}
		if len(rest) >= 4 && strings.EqualFold(rest[:4], `UNC\`) {
			return `\\` + rest[4:]
		}
	}
	return p
}

func joinHomeForOS(home, cleanRel string, windows bool) (string, error) {
	if !windows {
		return path.Join(home, cleanRel), nil
	}
	cleanHome, err := cleanWindowsAbsolutePath(windowsFilesystemPath(home))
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
	slog.Warn("private path filter rules cannot be applied; blocking file reads", "path", cfgPath, "err", err)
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

// maxPrivatePathNotes bounds the notes remembered as made.
const maxPrivatePathNotes = 1024

var logPrivatePathNote = func(what, path string, err error) {
	slog.Warn(what, "path", path, "err", err)
}

// notePrivatePath logs once what protection the private path lacks.
func (a *App) notePrivatePath(what, path string, err error) {
	if a == nil {
		return
	}
	key := what + "\x00" + path
	a.privatePathsWarnMu.Lock()
	noted := a.privatePathsNoted[key]
	if !noted {
		if a.privatePathsNoted == nil || len(a.privatePathsNoted) >= maxPrivatePathNotes {
			a.privatePathsNoted = make(map[string]bool)
		}
		a.privatePathsNoted[key] = true
	}
	a.privatePathsWarnMu.Unlock()
	if !noted {
		logPrivatePathNote(what, path, err)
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

// Each check gets one snapshot of protected roots. Directory entries
// share the snapshot taken after opening the directory. ctx is the request's.
func newPathFilter(ctx context.Context, a *App) *pathFilter {
	filter := &pathFilter{ctx: ctx, app: a, names: make(map[string]bool), ownNames: make(map[string]bool), scans: make(map[string][]string)}
	add, addPrefix := filter.add, filter.addPrefix
	var home, privatePathsFile string
	if a != nil {
		add(a.Secrets)
		add(a.CloudflareFile)
		add(a.VoiceFile)
		add(a.TerminalHolds)
		add(a.BridgesAddr)
		home = a.Home
		if a.StateDir != "" {
			filter.state = filter.addOwn(a.StateDir)
			for _, dir := range []string{a.Scratch, a.Worktrees} {
				if dir != "" {
					if st, err := pathStat(dir); err == nil && st.IsDir() && !os.SameFile(filter.state, st) {
						filter.workspaces = append(filter.workspaces, st)
					}
				}
			}
			privatePathsFile = filepath.Join(a.StateDir, privatePathsFileName)
			add(privatePathsFile)
		}
		if a.Browser != "" {
			filter.addOwn(a.Browser)
			// Screenshots are taken for agents to show. The directory must be
			// the browser's own, not a link or a junction put in its place.
			if st, err := os.Lstat(filepath.Join(a.Browser, browserShots)); err == nil && st.Mode().Type() == fs.ModeDir {
				filter.workspaces = append(filter.workspaces, st)
			}
		}
	}
	// A default directory can also be the active state directory. Its
	// workspace exceptions then apply; any other is private throughout.
	addVandra := func(dir string) {
		root := filepath.Join(dir, "vandra")
		if st, err := pathStat(root); err != nil || filter.state == nil || !os.SameFile(filter.state, st) {
			add(root)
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
	failClosed := func(err error) *pathFilter {
		a.warnPrivatePaths(privatePathsFile, err)
		return nil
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
	addUserConfig := func(dir string) {
		addVandra(dir)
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
		addVandra(dir)
		for _, name := range []string{"opencode", "fish/fish_history", "powershell/PSReadLine"} {
			add(filepath.Join(dir, name))
		}
	}
	for _, h := range homes {
		addUserConfig(filepath.Join(h, ".config"))
		addUserData(filepath.Join(h, ".local", "share"))
		addVandra(filepath.Join(h, ".local", "state"))
		for _, name := range []string{
			".ssh", ".gnupg", ".aws", ".netrc", ".git-credentials", ".kube", ".docker",
			".npmrc", ".pypirc", ".claude", ".claude.json", ".codex", ".pi", ".gemini", ".omp",
			".zsh_sessions", ".bash_sessions",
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
		addVandra(cfgDir)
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
		addVandra(xdg)
	}
	if err := filter.scanPrefixes(); err != nil {
		return failClosed(err)
	}
	a.clearPrivatePathsWarn()
	return filter
}

// Reject ambiguous namespaces before accessing a requested path. A share of
// this machine, or a drive's administrative share, may report different IDs
// from the local volume. Keep ordinary UNC shares available.
func windowsReadPath(p string) bool {
	clean, err := cleanWindowsAbsolutePath(p)
	if err != nil || clean != p && clean != strings.TrimSuffix(p, `\`) {
		return false
	}
	if host, share, ok := splitShare(p); ok && (loopbackHost(host) || administrativeShare(share)) {
		return false
	}
	if hasWindowsDrivePrefix(p) {
		p = p[2:]
	}
	return !strings.ContainsRune(p, ':')
}
