//go:build linux || darwin

package agyacp

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

func privateToolEntry(parent, name string) bool {
	name = strings.ToLower(name)
	switch parent {
	case "":
		// XDG caches can hold agent data. Trash can contain old logins.
		// Library includes the macOS keychains and application state.
		if name == ".cache" || name == ".trash" || strings.HasPrefix(name, ".trash-") || name == "library" {
			return true
		}
	case ".local":
		// Keep XDG data (including keyrings) and state private, but share bin and lib.
		if name == "share" || name == "state" {
			return true
		}
	}
	// Agent profiles, Google login fallbacks and the Node's account store.
	name = strings.TrimPrefix(name, ".")
	return name == "agy" || strings.HasPrefix(name, "agy-") || strings.HasPrefix(name, "agy.") ||
		strings.HasPrefix(name, "antigravity") || strings.HasPrefix(name, "gemini") ||
		strings.HasPrefix(name, "google") || name == "gcloud" || name == "vandra"
}

func overlapsToolPath(path, dir string) bool {
	return path == dir || strings.HasPrefix(path, dir+"/") || strings.HasPrefix(dir, path+"/")
}

func (a *Agent) syncToolLinks(acctHome string) error {
	home, err := filepath.EvalSymlinks(a.realHome)
	if err != nil {
		return err
	}
	accounts, err := filepath.EvalSymlinks(filepath.Join(a.dir, "accounts"))
	if err != nil {
		return err
	}
	// Either login store can live under an otherwise shareable dot directory.
	settings, _ := filepath.EvalSymlinks(a.cfg.Home)
	private := func(path string) bool {
		if overlapsToolPath(path, accounts) || (settings != "" && overlapsToolPath(path, settings)) {
			return true
		}
		if path == home || strings.HasPrefix(home, path+"/") || path == "/" {
			return true
		}
		rel, ok := strings.CutPrefix(path, home+"/")
		if !ok {
			return false
		}
		first, rest, _ := strings.Cut(rel, "/")
		first = strings.ToLower(first)
		if first == ".config" || first == ".local" {
			child, _, _ := strings.Cut(rest, "/")
			return child == "" || privateToolEntry(first, child)
		}
		return privateToolEntry("", first)
	}
	for _, parent := range []string{".config", ".local", ""} {
		dst := filepath.Join(acctHome, parent)
		if err := ensureRealDir(dst); err != nil {
			return err
		}
		src := filepath.Join(a.realHome, parent)
		if err := syncToolDirectory(home, parent, src, dst, private); err != nil {
			return err
		}
	}
	return nil
}

func syncToolDirectory(home, parent, src, dst string, private func(string) bool) error {
	resolved, err := filepath.EvalSymlinks(src)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	var sources []os.DirEntry
	aliased := resolved != filepath.Join(home, parent)
	if err == nil && (!aliased || !private(resolved)) {
		sources, err = os.ReadDir(src)
		if err != nil {
			return err
		}
	}
	// Directory entries give us the type without a stat per ordinary file.
	wanted := make(map[string]string)
	for _, entry := range sources {
		name := entry.Name()
		if parent == "" && !strings.HasPrefix(name, ".") {
			continue
		}
		path := filepath.Join(resolved, name)
		if private(path) || (aliased && privateToolEntry(parent, name)) {
			continue
		}
		if entry.Type()&os.ModeSymlink != 0 {
			target, err := filepath.EvalSymlinks(path)
			if err != nil || private(target) {
				continue
			}
		}
		wanted[name] = filepath.Join(src, name)
	}

	entries, err := os.ReadDir(dst)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		name := entry.Name()
		if entry.Type()&os.ModeSymlink == 0 || (parent == "" && !strings.HasPrefix(name, ".")) {
			delete(wanted, name)
			continue
		}
		path := filepath.Join(dst, name)
		target, err := os.Readlink(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if target == wanted[name] {
			delete(wanted, name)
			continue
		}
		if wanted[name] == "" && target != filepath.Join(src, name) && !privateToolEntry(parent, name) {
			if resolved, err := filepath.EvalSymlinks(path); err == nil && !private(resolved) {
				continue
			}
		}
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	for name, target := range wanted {
		if err := os.Symlink(target, filepath.Join(dst, name)); err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
	}
	return nil
}
