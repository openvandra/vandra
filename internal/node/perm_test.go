package node

import (
	"os"
	"runtime"
)

// privateMode says a file's mode keeps it to its user. On Windows modes
// say nothing of it: the state directory's own access list does.
func privateMode(m os.FileMode) bool {
	return runtime.GOOS == "windows" || m.Perm() == 0o600
}
