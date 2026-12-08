//go:build !windows

package claude

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

// engineWorkBase is where runs work, one folder for each conversation's
// key, on every machine alike: Claude Code tells the model where it runs,
// so it names nothing of this machine's and is the same wherever the
// conversation goes on.
const engineWorkBase = "/tmp/vandra-engine"

// engineWorkRoot is engineWorkBase as Claude Code names it, its links
// resolved: this user's alone. Held by another, no run starts, rather than
// one working elsewhere.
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

// engineWork makes the working folder of session under root anew, this
// user's alone: nothing a run of the session before left, as a process
// that ended without closing it, is there.
func engineWork(root, session string) (string, error) {
	dir := filepath.Join(root, session)
	if err := os.RemoveAll(dir); err != nil {
		return "", err
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		return "", err
	}
	return dir, own(dir)
}
