//go:build linux || darwin

package agentprocess

import (
	"bytes"
	"context"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app/internal/tail"
)

func TestTerminalAttachmentRestoresVisibleScreenWithoutKeystrokes(t *testing.T) {
	h, spec := holdEcho(t, nil, func(s *Spec) { s.Terminal = true })
	if err := h.Resize(90, 32); err != nil {
		t.Fatal(err)
	}
	if err := h.Write([]byte("hello\n")); err != nil {
		t.Fatal(err)
	}
	saw := make(chan bool, 1)
	go func() {
		var screen bytes.Buffer
		buf := make([]byte, 4096)
		for screen.Len() < 64<<10 {
			n, err := h.Output().Read(buf)
			screen.Write(buf[:n])
			if bytes.Contains(screen.Bytes(), []byte("echo hello")) {
				saw <- true
				return
			}
			if err != nil {
				break
			}
		}
		saw <- false
	}()
	select {
	case ok := <-saw:
		if !ok {
			t.Fatal("output ended")
		}
	case <-time.After(5 * time.Second):
		h.Release()
		t.Fatal("terminal did not echo")
	}
	h.Release()
	next, err := Attach(context.Background(), spec.Socket)
	if err != nil {
		t.Fatal(err)
	}
	defer next.Forget()
	defer next.Kill()
	if next.Pid != h.Pid || len(next.Input) != 0 {
		t.Fatalf("pid %d, kept input %d", next.Pid, len(next.Input))
	}
	screen, err := io.ReadAll(io.LimitReader(next.Output(), int64(next.Replay)))
	if err != nil || !bytes.Contains(screen, []byte("echo hello")) {
		t.Fatalf("screen %q, %v", screen, err)
	}
}

func TestTerminalDeltaAndRestoredCursor(t *testing.T) {
	screen := newTerminalScreen()
	defer func() { _ = screen.Close() }()
	if _, err := screen.WriteString("\x1b[?1049hmenu\x1b[2;1Hdraft\x1b[2D"); err != nil {
		t.Fatal(err)
	}
	first := screen.paint(true)
	if _, err := screen.WriteString("X"); err != nil {
		t.Fatal(err)
	}
	delta := screen.paint(false)
	if bytes.Contains(delta, []byte("menu")) || !bytes.Contains(delta, []byte("draXt")) {
		t.Fatalf("delta %q after %q", delta, first)
	}
	if got := screen.paint(true); !bytes.Contains(got, []byte("menu")) || !bytes.Contains(got, []byte("\x1b[2;5H")) {
		t.Fatalf("reattach %q", got)
	}
}

func TestTerminalExitRetainedAfterFinalScreenWriteFails(t *testing.T) {
	dir, err := os.MkdirTemp("", "vt-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	socket := filepath.Join(dir, "h.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = listener.Close() }()
	peer, err := net.Dial("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	_ = peer.Close()
	s := newTerminalScreen()
	defer func() { _ = s.Close() }()
	s.dirty = true
	h := holder{terminal: s, conn: conn, stderr: tail.New(maxStderr)}
	h.finish(nil)
	if h.conn != nil || h.exit == nil || s.dirty {
		t.Fatal("lost final terminal state after disconnect")
	}
}
