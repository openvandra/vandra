//go:build !windows

package agentprocess

import "os/exec"

func Command(name string, args ...string) (*exec.Cmd, error) {
	return exec.Command(name, args...), nil
}

// Argv is how to run argv without a shell: as it is, here.
func Argv(argv []string) ([]string, error) { return argv, nil }
