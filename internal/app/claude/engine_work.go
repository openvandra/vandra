//go:build !windows

package claude

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

// engineWorkBase is where the runs whose records their callers keep work,
// one folder each, named for their session, on every machine alike:
// Claude Code tells the model where it runs, and writes it into the
// record, so it names nothing of this machine's and is the same wherever
// the session goes on.
const engineWorkBase = "/tmp/vandra-engine"

// engineWorkRoot is engineWorkBase as Claude Code names it, its links
// resolved: this user's alone. Held by another, records are not kept,
// rather than kept naming another folder.
func engineWorkRoot() (string, error) {
	if err := os.Mkdir(engineWorkBase, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return "", err
	}
	if err := own(engineWorkBase); err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(engineWorkBase)
}

// own checks dir is a folder of this user's alone, not a link.
func own(dir string) error {
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !info.IsDir() || !ok || int(st.Uid) != os.Getuid() || info.Mode().Perm() != 0o700 {
		return errors.New("claude: " + dir + " is not this user's alone")
	}
	return nil
}

// engineWork makes the working folder of session under root, this user's
// alone.
func engineWork(root, session string) (string, error) {
	dir := filepath.Join(root, session)
	if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return "", err
	}
	return dir, own(dir)
}
