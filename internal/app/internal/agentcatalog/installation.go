package agentcatalog

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// LatestFor is where the newest release of the channel an installation
// follows is published; Latest for a channel not in Channels.
func (m Method) LatestFor(channel string) Source {
	if src, ok := m.Channels[channel]; ok {
		return src
	}
	return m.Latest
}

// maxSettings bounds the settings file read for a channel.
const maxSettings = 1 << 20

// Channel is the release channel the agent's own settings say its
// installations follow, or "" if they say none, which follows the
// vendor's default. Only Claude Code has one: the one setting
// "autoUpdatesChannel" is read from its user settings, which hold no
// credentials, and nothing else of the file is kept.
func (r Recipe) Channel(home string, getenv func(string) string) string {
	if r.ID != "claude" {
		return ""
	}
	dir := getenv("CLAUDE_CONFIG_DIR")
	if dir == "" {
		if home == "" {
			return ""
		}
		dir = filepath.Join(home, ".claude")
	}
	f, err := os.Open(filepath.Join(dir, "settings.json"))
	if err != nil {
		return ""
	}
	defer func() { _ = f.Close() }()
	var s struct {
		Channel string `json:"autoUpdatesChannel"`
	}
	data, err := io.ReadAll(io.LimitReader(f, maxSettings+1))
	if err != nil || len(data) > maxSettings || json.Unmarshal(data, &s) != nil {
		return ""
	}
	if s.Channel == "latest" || s.Channel == "stable" {
		return s.Channel
	}
	return ""
}

// Updatable says why m cannot update an installation whose program
// resolves to target, or nil if it can: npm and Homebrew update only an
// installation of the method's own package, never installing another
// package over it.
func (m Method) Updatable(target string) error {
	var got string
	switch m.Method {
	case npm, bun:
		got = npmPackage(target)
	case homebrew:
		got = caskOf(target)
	default:
		return nil
	}
	switch {
	case got == "":
		return fmt.Errorf("cannot tell which package %s was installed from", target)
	case got != m.Package:
		return fmt.Errorf("installed from the package %s, not %s; install it again to update it", got, m.Package)
	}
	return nil
}

// npmPackage is the package of the last node_modules directory in path,
// such as "@scope/name" or "name".
func npmPackage(path string) string {
	parts := strings.FieldsFunc(path, func(r rune) bool { return r == '/' || r == '\\' })
	for i := len(parts) - 2; i >= 0; i-- {
		if parts[i] != "node_modules" {
			continue
		}
		if strings.HasPrefix(parts[i+1], "@") {
			if i+2 < len(parts) {
				return parts[i+1] + "/" + parts[i+2]
			}
			return ""
		}
		return parts[i+1]
	}
	return ""
}

// caskOf is the Homebrew cask whose Caskroom directory holds path.
func caskOf(path string) string {
	parts := strings.FieldsFunc(path, func(r rune) bool { return r == '/' })
	for i := len(parts) - 2; i >= 0; i-- {
		if parts[i] == "Caskroom" {
			return parts[i+1]
		}
	}
	return ""
}

// Problem says why a program that printed versionOutput for "--version"
// does not meet q, or "" if it does.
func (q Requirement) Problem(versionOutput string) string {
	if q.Min == "" {
		return ""
	}
	got := Recipe{}.ParseVersion(versionOutput)
	v, ok := ParseVersionString(got)
	if !ok {
		return fmt.Sprintf("needs %s %s or newer, whose version cannot be read", q.Program, q.Min)
	}
	floor, _ := ParseVersionString(q.Min)
	if v.Compare(floor) < 0 {
		return fmt.Sprintf("needs %s %s or newer, not %s", q.Program, q.Min, got)
	}
	return ""
}
