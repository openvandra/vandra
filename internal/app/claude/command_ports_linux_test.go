package claude

import (
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/internal/agentprocess"
)

// Give a child a listening socket and a task output file. The test
// process keeps its own copy, which must never be attributed to a task.
func startPortFixture(t *testing.T, path string) (uint32, func()) {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	fd, err := ln.(*net.TCPListener).File()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = fd.Close() }()
	out, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = out.Close() }()
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestCommandListenerChild$")
	cmd.Env = append(os.Environ(), "VANDRA_PORT_FIXTURE=1")
	cmd.Stdout = out
	cmd.ExtraFiles = []*os.File{fd}
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	stop := func() {
		if cmd.ProcessState == nil {
			_ = in.Close()
			_ = cmd.Wait()
		}
	}
	t.Cleanup(stop)
	return uint32(ln.Addr().(*net.TCPAddr).Port), stop
}

func TestCommandListenerChild(t *testing.T) {
	if os.Getenv("VANDRA_PORT_FIXTURE") == "1" {
		_, _ = os.Stdin.Read(make([]byte, 1))
	}
}

func TestCommandPortsBelongToTheLiveShell(t *testing.T) {
	t.Setenv("CLAUDE_CODE_TMPDIR", t.TempDir())
	s := app.SessionRef{ID: "session", Native: "12345678-1234-4000-8000-000000000001", Cwd: t.TempDir()}
	root, _ := tempRoot()
	tasks := filepath.Join(root, projectFolder(s.Cwd), s.Native, "tasks")
	if err := os.MkdirAll(tasks, 0700); err != nil {
		t.Fatal(err)
	}
	port, stop := startPortFixture(t, filepath.Join(tasks, "web.output"))
	startPortFixture(t, filepath.Join(tasks, "other.output"))
	p := &process{h: &agentprocess.Held{Pid: os.Getpid()}, native: s.Native, commandsLive: liveCommands{session: s.Native, runs: map[string]string{"web": "run"}}}
	a := &Agent{Projects: t.TempDir(), procs: map[string]*session{s.ID: {proc: p}}}
	names := []string{"web", "other"}
	got, err := a.CommandPorts(t.Context(), s, names)
	if err != nil || len(got) != 1 || got[0].Task != "web" || got[0].Port != port {
		t.Fatalf("ports %v, want web on %d, err %v", got, port, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := a.CommandPorts(ctx, s, names); !errors.Is(err, context.Canceled) {
		t.Fatal("cancellation ignored")
	}
	other := s
	other.Native = "12345678-1234-4000-8000-000000000002"
	if got, err := a.CommandPorts(t.Context(), other, names); err != nil || len(got) != 0 {
		t.Fatalf("another session: %v %v", got, err)
	}
	stop()
	if got, err := a.CommandPorts(t.Context(), s, names); err != nil || len(got) != 0 {
		t.Fatalf("departed child: %v %v", got, err)
	}
}
