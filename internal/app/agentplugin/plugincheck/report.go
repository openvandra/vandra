package plugincheck

import (
	"fmt"
	"io"
)

// report tells what each step came to, a line each, as it is known.
type report struct {
	w      io.Writer
	failed int
}

func (r *report) say(outcome, step, format string, args ...any) {
	_, _ = fmt.Fprintf(r.w, "%-4s  %-12s  %s\n", outcome, step, fmt.Sprintf(format, args...))
}

func (r *report) ok(step, format string, args ...any)   { r.say("ok", step, format, args...) }
func (r *report) skip(step, format string, args ...any) { r.say("skip", step, format, args...) }

// note tells what a Node takes but its author may not have meant.
func (r *report) note(step, format string, args ...any) { r.say("note", step, format, args...) }

func (r *report) fail(step, format string, args ...any) {
	r.failed++
	r.say("FAIL", step, format, args...)
}
