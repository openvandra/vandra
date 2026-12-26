package app

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	ossignal "os/signal"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app/internal/agentprocess"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// The helper owns its TCP connection until exit and never reads its terminal.
func TestTerminalChild(t *testing.T) {
	addr := os.Getenv("VANDRA_TEST_TERMINAL_CHILD")
	if addr == "" {
		return
	}
	ossignal.Ignore(syscall.SIGHUP)
	conn, err := net.DialTimeout("tcp", addr, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	_, _ = io.Copy(io.Discard, conn)
}

func TestTerminalProcessLifecycle(t *testing.T) {
	for _, how := range []string{"tab", "archive", "shutdown", "shell exit"} {
		t.Run(how, func(t *testing.T) {
			listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = listener.Close() })
			t.Setenv("VANDRA_TEST_TERMINAL_CHILD", listener.Addr().String())
			exe, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			t.Setenv("VANDRA_TEST_TERMINAL_EXE", exe)
			name := "/bin/sh"
			command := `"$VANDRA_TEST_TERMINAL_EXE" -test.run=^TestTerminalChild$`
			background := "set -m; " + command + " &"
			if runtime.GOOS == "windows" {
				name, err = terminalShell(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				command = `"%VANDRA_TEST_TERMINAL_EXE%" -test.run=TestTerminalChild$`
				background = `start "" /b ` + command
			}
			var ts terminals
			s, err := ts.open(terminalKey{sid, sid}, t.TempDir(), name)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(ts.shutdown)
			startChild := func(line string) net.Conn {
				t.Helper()
				s.input <- []byte(line + "\r")
				if err := listener.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
					t.Fatal(err)
				}
				conn, err := listener.Accept()
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = conn.Close() })
				return conn
			}
			children := []net.Conn{startChild(background)}
			if how != "shell exit" {
				if runtime.GOOS != "windows" {
					command = "stty raw -echo; " + command
				}
				children = append(children, startChild(command))
			}
			switch how {
			case "tab":
				in, _ := proto.Marshal(&apppb.TerminalInput{Action: &apppb.TerminalInput_Stop{Stop: true}})
				ch := newPipeChannel()
				ch.toServer <- in
				close(ch.toServer)
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				go func() { _ = s.receive(ctx, ch) }()
			case "archive":
				ts.stop(sid)
			case "shutdown":
				// Keep the writer busy while the foreground helper ignores stdin.
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				go func() {
					block := make([]byte, 16<<10)
					for {
						select {
						case s.input <- block:
						case <-ctx.Done():
							return
						case <-s.done:
							return
						}
					}
				}()
				deadline := time.Now().Add(5 * time.Second)
				for len(s.input) < cap(s.input) && time.Now().Before(deadline) {
					time.Sleep(time.Millisecond)
				}
				if len(s.input) != cap(s.input) {
					t.Fatal("input did not saturate")
				}
				go ts.shutdown()
			case "shell exit":
				s.input <- []byte("exit\r")
			}
			select {
			case <-s.done:
			case <-time.After(12 * time.Second):
				t.Fatal("terminal did not shut down")
			}
			for i, conn := range children {
				if err := conn.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
					t.Fatal(err)
				}
				var b [1]byte
				_, err := conn.Read(b[:])
				// Winsock reports WSAECONNRESET when a job is terminated.
				reset := runtime.GOOS == "windows" && errors.Is(err, syscall.Errno(10054))
				if !errors.Is(err, io.EOF) && !reset {
					t.Fatalf("child %d still holds its connection: %v", i, err)
				}
			}
		})
	}
}

func TestHeldTerminalReapsJobsAfterLeaderExit(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("Unix agent terminal")
	}
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = listener.Close() }()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir, err := os.MkdirTemp("", "vh")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	h, err := agentprocess.Hold(t.Context(), nil, agentprocess.Spec{
		Terminal: true, Socket: filepath.Join(dir, "socket"), Name: "/bin/sh", Dir: dir,
		Args: []string{"-c", `set -m; "$1" -test.run=^TestTerminalChild$ & read line`, "sh", exe},
		Env:  append(os.Environ(), "VANDRA_TEST_TERMINAL_CHILD="+listener.Addr().String()),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Forget()
	defer h.Kill()
	go func() { _, _ = io.Copy(io.Discard, h.Output()) }()
	if err := listener.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	child, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = child.Close() }()
	if err := h.Write([]byte("exit\r")); err != nil {
		t.Fatal(err)
	}
	select {
	case <-h.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("holder waited for a background job before reaping the leader")
	}
	if err := child.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatal(err)
	}
	var b [1]byte
	if _, err := child.Read(b[:]); !errors.Is(err, io.EOF) {
		t.Fatalf("terminal job survived leader exit: %v", err)
	}
}
