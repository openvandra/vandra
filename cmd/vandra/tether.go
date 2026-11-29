package main

import (
	"bufio"
	"io"

	"github.com/Bowl42/vandra/internal/app"
)

// tether reads the app's word on how the Node it started ends: "stop", as
// it quits, interrupts agents' turns; its input closing, as when it goes
// to come back (an update) or dies, leaves them running. Windows has no
// signals to say which.
func tether(in io.Reader) error {
	lines := bufio.NewScanner(in)
	for lines.Scan() {
		if lines.Text() == "stop" {
			return nil
		}
	}
	return app.ErrDetached
}
