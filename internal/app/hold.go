package app

import (
	"io"

	"github.com/openvandra/vandra/internal/app/browser"
	"github.com/openvandra/vandra/internal/app/internal/agentprocess"
)

// RunHolder runs as an agent's holder: it reads what to run from spec,
// says on ready once it serves, and keeps the agent running while Nodes
// come and go. See agentprocess.
func RunHolder(spec io.Reader, ready io.WriteCloser) error {
	return agentprocess.RunHolder(spec, ready)
}

// RunBrowserPipe runs the browser of command with its DevTools pipe on
// stdin and stdout, for a holder to hold; it returns once the browser
// has exited.
func RunBrowserPipe(command []string, stdin io.Reader, stdout io.Writer) error {
	return browser.RunPipe(command, stdin, stdout)
}
