package agentprocess

import (
	"os/exec"
	"path/filepath"
	"strings"
)

func Command(name string, args ...string) (*exec.Cmd, error) {
	argv, err := Argv(append([]string{name}, args...))
	if err != nil {
		return nil, err
	}
	return exec.Command(argv[0], argv[1:]...), nil
}

// Argv is how to run argv without a shell. CreateProcess cannot run a
// batch file, and cmd.exe would read its arguments as shell syntax, so a
// batch file npm wrote runs as what it starts; any other is refused.
func Argv(argv []string) ([]string, error) {
	path, err := exec.LookPath(argv[0])
	if err != nil {
		return nil, err
	}
	switch strings.ToLower(filepath.Ext(path)) {
	case ".cmd", ".bat":
		return batchArgv(path, argv[1:], func() (string, error) { return exec.LookPath("node.exe") })
	}
	return append([]string{path}, argv[1:]...), nil
}
