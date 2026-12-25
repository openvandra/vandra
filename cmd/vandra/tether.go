package main

import (
	"bufio"
	"io"

	"github.com/openvandra/vandra/internal/app"
)

// tether reads the app's word on how the Node it started ends: "stop", as
// it quits, interrupts agents' turns; its input closing, as when it goes
// to come back (an update) or dies, leaves them running. Windows has no
// signals to say which. "drain", as the app is about to relaunch the Node
// for a new build, is passed on to relaunching, if any.
func tether(in io.Reader, relaunching chan<- struct{}) error {
	lines := bufio.NewScanner(in)
	for lines.Scan() {
		switch lines.Text() {
		case "stop":
			return nil
		case "drain":
			select {
			case relaunching <- struct{}{}:
			default:
			}
		}
	}
	return app.ErrDetached
}
