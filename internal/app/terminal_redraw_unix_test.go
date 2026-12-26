//go:build !windows

package app

import (
	"bytes"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app/internal/agentprocess"
)

func TestTerminalRepaintsTruncatedFullScreen(t *testing.T) {
	// A screen editor only sends changed cells. Once its initial draw has
	// rolled out of history, only the editor can restore the missing text.
	const entry = "\x1b[?1049h\x1b[?2004hfirst screen"
	const update = "\x1b[48;5;11m\x1b[2Jlast update"
	p, err := agentprocess.StartPTY("/bin/sh", []string{"-c", `
 trap 'printf "\033[0m\033[H\033[2Jredrawn"; exit' WINCH
 printf '%s%70000s%s' "$1" ' ' "$2"
 read line
 `, "editor", entry, update}, t.TempDir(), []string{"TERM=xterm-256color"})
	if err != nil {
		t.Fatal(err)
	}
	s := shell{pty: p, stream: p.Stream, changed: make(chan struct{})}
	drained := make(chan struct{})
	go func() { defer close(drained); s.read() }()
	done := make(chan struct{})
	go func() { _ = p.Wait(drained); close(done) }()
	defer func() { p.Kill(); <-done }()
	deadline := time.After(10 * time.Second)
	for {
		s.mu.Lock()
		written, changed := s.written, s.changed
		s.mu.Unlock()
		if written >= int64(len(entry)+70000+len(update)) {
			break
		}
		select {
		case <-done:
			t.Fatal("editor exited before the last update")
		case <-deadline:
			t.Fatal("no terminal output")
		case <-changed:
		}
	}
	replay, at, _ := s.screen(-1)
	if !replay.Restart || !bytes.HasPrefix(replay.Data, []byte("\x1b[?1049h\x1b[?2004h")) || !bytes.HasSuffix(replay.Data, []byte(update)) {
		t.Fatal("lost alternate screen, paste mode or last update on truncated replay")
	}
	select {
	case <-deadline:
		t.Fatal("editor did not repaint")
	case <-done:
	}
	final, _, _ := s.screen(at)
	if !bytes.Contains(final.Data, []byte("redrawn")) {
		t.Fatal("editor exited before repainting")
	}
}
