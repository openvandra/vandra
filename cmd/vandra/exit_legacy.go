package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// Release requires separate controller approval for this destructive migration.
// Run under the hosted Exit lock, before starting plugins. Remove links first
// so an interrupted migration can be retried. Once kept is gone this is a no-op.
func sweepLegacyKept(dir string) error {
	if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir || filepath.Dir(dir) == dir {
		return errors.New("invalid legacy Exit directory")
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return errors.New("unexpected legacy Exit root")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	var path string
	for _, part := range []string{"agents", "claude", "engine", "kept"} {
		path = filepath.Join(path, part)
		info, err := root.Lstat(path)
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return errors.New("unexpected legacy Exit path")
		}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	config := filepath.Join(home, ".claude")
	if err := removeLegacyLinks(config, filepath.Join(dir, path)); err != nil {
		return err
	}
	if extra := os.Getenv("CLAUDE_CONFIG_DIR"); extra != "" && extra != config {
		if err := removeLegacyLinks(extra, filepath.Join(dir, path)); err != nil {
			return err
		}
	}
	return root.RemoveAll(path)
}

func removeLegacyLinks(config, kept string) error {
	projects := filepath.Join(config, "projects")
	info, err := os.Lstat(projects)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.IsDir() || !filepath.IsAbs(projects) {
		return errors.New("unexpected Claude projects directory")
	}
	entries, err := os.ReadDir(projects)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.Type()&os.ModeSymlink == 0 {
			continue
		}
		link := filepath.Join(projects, entry.Name())
		target, err := os.Readlink(link)
		if err != nil {
			return err
		}
		if filepath.Clean(target) != target || !strings.HasPrefix(target, kept+"/") {
			continue
		}
		id, leaf, ok := strings.Cut(strings.TrimPrefix(target, kept+"/"), "/")
		if !ok || id == "" || leaf != "project" {
			continue
		}
		if err := os.Remove(link); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}
