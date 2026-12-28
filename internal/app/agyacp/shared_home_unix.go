//go:build linux || darwin

package agyacp

import (
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
)

func sharedHomeName(name string) bool {
	if !fs.ValidPath(name) || name == "." || strings.ContainsRune(name, 0) {
		return false
	}
	parent, child, nested := strings.Cut(name, "/")
	if nested && (parent != ".config" || strings.Contains(child, "/")) {
		return false
	}
	lower := strings.ToLower(name)
	switch lower {
	case ".config", ".gemini", "library", ".vandra", ".config/vandra", ".config/gcloud", ".config/gemini":
		return false
	}
	return !strings.HasPrefix(lower, ".antigravity") && !strings.HasPrefix(lower, ".config/google") &&
		!strings.HasPrefix(lower, ".config/antigravity")
}

// A login can be created after preparation. Resolve its existing ancestors
// even when the final settings directory doesn't exist yet.
func resolvedHomePath(path string) string {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return resolved
	}
	parent := filepath.Dir(path)
	if parent == path {
		return path
	}
	return filepath.Join(resolvedHomePath(parent), filepath.Base(path))
}

func (a *Agent) privateHomePaths() []string {
	plugin := resolvedHomePath(a.dir)
	paths := []string{plugin}
	for _, dir := range []string{a.dir, plugin} {
		if filepath.Base(filepath.Dir(dir)) == "agents" {
			paths = append(paths, filepath.Dir(filepath.Dir(dir)))
		}
	}
	if a.cfg.Home != "" {
		paths = append(paths, a.cfg.Home)
	}
	for _, name := range []string{".gemini", "Library", ".vandra", ".config/vandra", ".config/gcloud", ".config/gemini"} {
		paths = append(paths, filepath.Join(a.realHome, name))
	}
	// A private profile can itself be a symlink into a requested directory.
	for _, pattern := range []string{".antigravity*", ".config/google*", ".config/antigravity*"} {
		names, _ := fs.Glob(os.DirFS(a.realHome), pattern)
		for _, name := range names {
			paths = append(paths, filepath.Join(a.realHome, name))
		}
	}
	for index, path := range paths {
		paths[index] = strings.ToLower(resolvedHomePath(path))
	}
	return paths
}

func overlapsPrivateHome(path string, private []string) bool {
	path = strings.TrimSuffix(strings.ToLower(path), "/") + "/"
	for _, dir := range private {
		prefix := strings.TrimSuffix(dir, "/") + "/"
		if strings.HasPrefix(path, prefix) || strings.HasPrefix(prefix, path) {
			return true
		}
	}
	return false
}

func (a *Agent) sharedHomeEntries(data []byte) map[string]bool {
	wanted := make(map[string]bool)
	var private []string
	line := 0
	for text := range strings.Lines(string(data)) {
		line++
		name := strings.TrimSpace(text)
		if strings.HasPrefix(name, "#") {
			continue
		}
		if !sharedHomeName(name) {
			slog.Warn("agy-acp: invalid shared-home entry", "line", line)
			continue
		}
		child, config := strings.CutPrefix(name, ".config/")
		if slices.Contains(homeSymlinks, name) || (config && slices.Contains(configSymlinks, child)) {
			continue
		}
		source, err := filepath.EvalSymlinks(filepath.Join(a.realHome, name))
		if err != nil {
			continue
		}
		if private == nil {
			private = a.privateHomePaths()
		}
		if overlapsPrivateHome(source, private) {
			slog.Warn("agy-acp: private shared-home entry", "line", line)
			continue
		}
		wanted[name] = true
	}
	return wanted
}

// An account can replace a link with its own, even to the same target.
type sharedLink struct {
	Inode    uint64
	Modified int64
}

func sharedLinkAt(path, target string) (sharedLink, bool) {
	info, err := os.Lstat(path)
	if err != nil || info.Mode()&os.ModeSymlink == 0 {
		return sharedLink{}, false
	}
	link, err := os.Readlink(path)
	if err != nil || link != target {
		return sharedLink{}, false
	}
	return sharedLink{uint64(info.Sys().(*syscall.Stat_t).Ino), info.ModTime().UnixNano()}, true
}

func readHomeList(path string) ([]byte, error) {
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil, errors.New("agy-acp: expected a regular file for home sharing")
	}
	return io.ReadAll(file)
}

func (a *Agent) syncSharedHome(acctDir, acctHome string) error {
	list := filepath.Join(a.dir, "shared-home")
	manifest := filepath.Join(acctDir, "shared-home.json")
	if _, err := os.Lstat(list); errors.Is(err, os.ErrNotExist) {
		if _, err := os.Lstat(manifest); errors.Is(err, os.ErrNotExist) {
			return nil
		}
	}
	// Plugin generations can prepare the same HOME under shared account locks.
	lock, err := os.Open(acctHome)
	if err != nil {
		return err
	}
	defer func() { _ = lock.Close() }()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	data, err := readHomeList(list)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		slog.Warn("agy-acp: cannot read shared-home")
		return nil
	}
	wanted := a.sharedHomeEntries(data)
	previous := make(map[string]sharedLink)
	data, err = readHomeList(manifest)
	if err == nil {
		if err := json.Unmarshal(data, &previous); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return a.updateSharedLinks(acctHome, manifest, wanted, previous)
}

func (a *Agent) updateSharedLinks(acctHome, manifest string, wanted map[string]bool, previous map[string]sharedLink) error {
	owned := make(map[string]sharedLink)
	for name, saved := range previous {
		if !sharedHomeName(name) {
			continue
		}
		path := filepath.Join(acctHome, name)
		current, ok := sharedLinkAt(path, filepath.Join(a.realHome, name))
		if !ok || current != saved {
			continue
		}
		if wanted[name] {
			owned[name] = saved
		} else if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	for name := range wanted {
		if _, ok := owned[name]; ok {
			continue
		}
		target := filepath.Join(a.realHome, name)
		path := filepath.Join(acctHome, name)
		if err := os.Symlink(target, path); err != nil {
			if !errors.Is(err, os.ErrExist) {
				slog.Warn("agy-acp: cannot link shared-home entry")
			}
			continue
		}
		if created, ok := sharedLinkAt(path, target); ok {
			owned[name] = created
		}
	}
	if maps.Equal(previous, owned) {
		return nil
	}
	if len(owned) == 0 {
		return os.Remove(manifest)
	}
	data, err := json.Marshal(owned)
	if err == nil {
		err = writeAccountFile(manifest, data, 0o600)
	}
	if err != nil {
		// A retry must not mistake an unrecorded link for an account's own.
		for name, created := range owned {
			path := filepath.Join(acctHome, name)
			if previous[name] == created {
				continue
			}
			if current, ok := sharedLinkAt(path, filepath.Join(a.realHome, name)); ok && current == created {
				_ = os.Remove(path)
			}
		}
	}
	return err
}
