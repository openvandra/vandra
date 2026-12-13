//go:build !windows

package claude

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
)

func engineRoot(base string) (string, error) {
	if err := os.MkdirAll(base, 0700); err != nil {
		return "", err
	}
	if err := own(base); err != nil {
		return "", err
	}
	root, err := filepath.EvalSymlinks(base)
	if err != nil {
		return "", err
	}
	return filepath.Abs(root)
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
