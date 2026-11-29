// Package hidden starts programs so that none of them, nor what they
// start in turn, opens a console window: on Windows a console program
// started by one with no console gets a new, visible one.
package hidden

import (
	"context"
	"os/exec"
)

// Command is exec.Command, hidden.
func Command(name string, args ...string) *exec.Cmd {
	return Hide(exec.Command(name, args...))
}

// CommandContext is exec.CommandContext, hidden.
func CommandContext(ctx context.Context, name string, args ...string) *exec.Cmd {
	return Hide(exec.CommandContext(ctx, name, args...))
}
