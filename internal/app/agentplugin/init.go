package agentplugin

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// Init is what the Node gives a plugin as it starts it: a directory of its
// own and, where the Node chose one, the agent's program to run and
// directories to put first on its search path.
type Init struct {
	// ExtraEnv applies only to the local process, never the initialize message.
	ExtraEnv  []string
	LegacyIDs []string
	Vault     string
	Exit      bool
	Dir       string
	Program   string
	Path      []string
	// Version is Program's version as the Node found it, empty if unknown.
	Version string
}

// Command is the program to run as name: the one the Node chose, which
// must be there to run, or else name as found on the search path.
func (i Init) Command(name string) (string, error) {
	if i.Program == "" {
		return exec.LookPath(name)
	}
	info, err := os.Stat(i.Program)
	switch {
	case err != nil:
		return "", fmt.Errorf("the program chosen for %s, %s, is missing", name, i.Program)
	case !info.Mode().IsRegular() || runtime.GOOS != "windows" && info.Mode().Perm()&0o111 == 0:
		return "", fmt.Errorf("the program chosen for %s, %s, cannot be run", name, i.Program)
	}
	return i.Program, nil
}

// searchPath puts dirs first on this process's search path, for the
// agent's programs it runs.
func searchPath(dirs []string) {
	if len(dirs) == 0 {
		return
	}
	var clean []string
	for _, d := range dirs {
		if filepath.IsAbs(d) {
			clean = append(clean, d)
		}
	}
	if old := os.Getenv("PATH"); old != "" {
		clean = append(clean, old)
	}
	_ = os.Setenv("PATH", strings.Join(clean, string(os.PathListSeparator)))
}
