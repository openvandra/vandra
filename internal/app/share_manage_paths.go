package app

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

func confinedPath(cwd, path string) error {
	if err := localSharePath(path); err != nil {
		return err
	}
	if path == "" {
		path = "."
	}
	root, err := os.OpenRoot(cwd)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	// Root.Stat follows symlinks while enforcing the directory boundary, including
	// existing ancestors of a path whose final file has been deleted.
	if _, err := root.Stat(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return forbidden()
	}
	return nil
}

func localSharePath(path string) error {
	if filepath.IsAbs(path) || len(path) > maxFilePath {
		return forbidden()
	}
	for _, part := range strings.Split(filepath.ToSlash(path), "/") {
		if part == ".." {
			return forbidden()
		}
	}
	return nil
}

// ListChanges paths retain their repository-relative meaning inside a share.
func repositoryPath(cwd, top, path string) (string, error) {
	dir, err := filepath.EvalSymlinks(cwd)
	if err != nil {
		return "", err
	}
	root, err := filepath.EvalSymlinks(top)
	if err != nil {
		return "", err
	}
	if path == "" {
		prefix, err := filepath.Rel(root, dir)
		if err != nil {
			return "", err
		}
		if !filepath.IsLocal(prefix) {
			return "", forbidden()
		}
		return filepath.ToSlash(prefix), nil
	}
	relative, err := filepath.Rel(dir, filepath.Join(root, filepath.FromSlash(path)))
	if err != nil {
		return "", err
	}
	if err := confinedPath(cwd, relative); err != nil {
		return "", err
	}
	return path, nil
}
