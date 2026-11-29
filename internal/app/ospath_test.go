package app

import (
	"os"
	"path/filepath"
	"runtime"
)

// osPath is p, written with slashes from the root, as this system writes
// an absolute path.
func osPath(p string) string {
	if runtime.GOOS == "windows" {
		return `C:` + filepath.FromSlash(p)
	}
	return p
}

// privateMode says a file's mode keeps it to its user. On Windows modes
// say nothing of it: the state directory's own access list does.
func privateMode(m os.FileMode) bool {
	return runtime.GOOS == "windows" || m.Perm() == 0o600
}
