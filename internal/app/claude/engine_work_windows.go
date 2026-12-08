package claude

import (
	"errors"
	"os"
	"path/filepath"
)

// engineWorkRoot is where runs work, one folder for each conversation's
// key, on every machine alike: Claude Code tells the model where it runs,
// so it names nothing of this machine's and is the same wherever the
// conversation goes on.
func engineWorkRoot() (string, error) {
	base := os.Getenv("ProgramData")
	if base == "" {
		return "", errors.New("claude: no ProgramData folder")
	}
	root := filepath.Join(base, "Vandra", "engine")
	if err := os.MkdirAll(root, 0o700); err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(root)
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
