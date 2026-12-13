package claude

import (
	"os"
	"path/filepath"
)

func engineWorkRoot(base string) (string, error) {
	if err := os.MkdirAll(base, 0700); err != nil {
		return "", err
	}
	root, err := filepath.EvalSymlinks(base)
	return filepath.Join(root, "work"), err
}

// engineWork makes the working folder of session under root anew:
// nothing a run of the session before left is there.
func engineWork(root, session string) (string, error) {
	dir := filepath.Join(root, session)
	if err := os.RemoveAll(dir); err != nil {
		return "", err
	}
	return dir, os.MkdirAll(dir, 0o700)
}
