package plugincheck

import (
	"errors"
	"fmt"
	"io"

	"github.com/openvandra/vandra/internal/app/agentplugin"
)

// report tells what each step came to, a line each, as it is known.
type report struct {
	w      io.Writer
	failed int
	// over is set once the check is interrupted: what fails then says
	// nothing of the plugin.
	over func() error
	// lost says why the plugin stopped by itself, if it did, and told
	// that the report has.
	lost func() error
	told bool
}

func (r *report) say(outcome, step, format string, args ...any) {
	if r.over() != nil {
		return
	}
	_, _ = fmt.Fprintf(r.w, "%-4s  %-12s  %s\n", outcome, step, fmt.Sprintf(format, args...))
}

func (r *report) ok(step, format string, args ...any)   { r.say("ok", step, format, args...) }
func (r *report) skip(step, format string, args ...any) { r.say("skip", step, format, args...) }

// note tells what a Node takes but its author may not have meant.
func (r *report) note(step, format string, args ...any) { r.say("note", step, format, args...) }

// fail tells first that the plugin stopped by itself, if it did: what
// fails after is likely to come of that.
func (r *report) fail(step, format string, args ...any) {
	r.stopped()
	r.failed++
	r.say("FAIL", step, format, args...)
}

// stopped reports whether the plugin stopped by itself, telling it once.
func (r *report) stopped() bool {
	if r.told {
		return true
	}
	err := r.lost()
	if err == nil {
		return false
	}
	r.told = true
	r.failed++
	if errors.Is(err, agentplugin.ErrStopped) {
		r.say("FAIL", "running", "the program ended, or closed its standard output, without being asked to; in a Node every turn it was running fails")
	} else {
		r.say("FAIL", "running", "the Node gives the program up, with every turn it was running: %v; only the protocol may go to standard output", err)
	}
	return true
}
