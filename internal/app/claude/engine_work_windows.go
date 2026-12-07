package claude

import (
	"errors"
	"os"
	"path/filepath"
)

// engineWorkRoot is where the runs whose records their callers keep work,
// one folder each, named for their session, on every machine alike:
// Claude Code tells the model where it runs, and writes it into the
// record, so it names nothing of this machine's and is the same wherever
// the session goes on.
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

// engineWork makes the working folder of session under root.
func engineWork(root, session string) (string, error) {
	dir := filepath.Join(root, session)
	return dir, os.MkdirAll(dir, 0o700)
}
