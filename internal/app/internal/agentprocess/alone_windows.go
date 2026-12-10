package agentprocess

import "os/exec"

// startAlone starts cmd in a job of its own; kill stops it with all it
// started.
func startAlone(cmd *exec.Cmd) (kill func(), err error) {
	tree, err := Start(cmd)
	if err != nil {
		return nil, err
	}
	return tree.Kill, nil
}
