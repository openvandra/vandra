package node

import "strings"

// Child diagnostics are bounded. Only listener failures are exposed; native
// agent diagnostics remain private to the child.
type exitHostErrors struct{ tail []byte }

func (e *exitHostErrors) Write(p []byte) (int, error) {
	n := len(p)
	const limit = 4096
	if len(p) >= limit {
		e.tail = append(e.tail[:0], p[len(p)-limit:]...)
		return n, nil
	}
	if len(e.tail)+len(p) > limit {
		e.tail = e.tail[len(e.tail)+len(p)-limit:]
	}
	e.tail = append(e.tail, p...)
	return n, nil
}
func (e *exitHostErrors) listenerFailure() string {
	for _, line := range strings.Split(string(e.tail), "\n") {
		if msg := strings.TrimPrefix(line, "vandra: "); IsListenerFailure(msg) {
			return msg
		}
	}
	return ""
}

// lastLines is the end of what the child wrote, for the Node's own log
// only: its last few lines, as a fatal error or a crash's, bounded.
func (e *exitHostErrors) lastLines() string {
	const maxLines, maxBytes = 8, 1024
	tail := e.tail
	if len(tail) > maxBytes {
		tail = tail[len(tail)-maxBytes:]
	}
	text := strings.TrimSpace(strings.ToValidUTF8(string(tail), "?"))
	lines := strings.Split(text, "\n")
	if len(lines) > maxLines {
		lines = lines[len(lines)-maxLines:]
	}
	return strings.Join(lines, "\n")
}
