package main

import (
	"os"
	"os/signal"
	"syscall"

	"github.com/Bowl42/vandra/internal/app"
)

// holdCommand is the subcommand a Node runs an agent's holder with; it is
// not for people to run.
const holdCommand = "agent-hold"

func runHold() error {
	// The holder outlives the terminal or app the Node ran from.
	signal.Ignore(syscall.SIGHUP, syscall.SIGINT)
	return app.RunHolder(os.Stdin, readyOut{os.Stdout})
}

// browserPipeCommand is the subcommand a holder runs the Node's browser
// with; it is not for people to run.
const browserPipeCommand = "browser-pipe"

func runBrowserPipe(args []string) error {
	signal.Ignore(syscall.SIGHUP, syscall.SIGINT)
	return app.RunBrowserPipe(args, os.Stdin, os.Stdout)
}

// browserPipe is how a holder runs the Node's browser: this same program.
func browserPipe() ([]string, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	return []string{exe, browserPipeCommand}, nil
}

// holder is how this Node runs holders: this same program.
func holder() ([]string, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	return []string{exe, holdCommand}, nil
}
