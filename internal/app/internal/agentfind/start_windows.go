package agentfind

import (
	"os/exec"

	"github.com/Bowl42/vandra/internal/app/internal/agentprocess"
)

// startAlone starts cmd in a job of its own; kill stops it with all it
// started.
func startAlone(cmd *exec.Cmd) (kill func(), err error) {
	tree, err := agentprocess.Start(cmd)
	if err != nil {
		return nil, err
	}
	return tree.Kill, nil
}
