//go:build !windows

package node

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestDirLockPreventsInterleavedStarts(t *testing.T) {
	dir := shortDir(t)
	// Leave a stale control socket on disk so the first caller enters the
	// probe-and-remove path.
	stalePath := filepath.Join(dir, controlName)
	stale, err := net.Listen("unix", stalePath)
	if err != nil {
		t.Fatal(err)
	}
	stale.(*net.UnixListener).SetUnlinkOnClose(false)
	_ = stale.Close()

	origDial := dialControlSocket
	dialControlSocket = func(string, time.Duration) (net.Conn, error) {
		return nil, syscall.ECONNREFUSED
	}
	t.Cleanup(func() { dialControlSocket = origDial })

	var secondErr error
	beforeStaleControlRemove = func() {
		// While the first caller holds the lock between probing and unlinking,
		// a competing caller must be rejected immediately.
		ln2, err := listenControl(dir)
		if ln2 != nil {
			_ = ln2.Close()
		}
		secondErr = err
	}
	t.Cleanup(func() { beforeStaleControlRemove = nil })

	ln1, err := listenControl(dir)
	if err != nil {
		t.Fatalf("first listenControl failed: %v", err)
	}
	defer func() { _ = ln1.Close() }()

	if !errors.Is(secondErr, ErrDirLocked) {
		t.Fatalf("second listenControl err = %v, want ErrDirLocked", secondErr)
	}
}

func TestDirLockPreservesSocketOnUncertainProbeError(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
	}{
		{"timeout", context.DeadlineExceeded},
		{"eagain", syscall.EAGAIN},
		{"eperm", syscall.EPERM},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := shortDir(t)
			sockPath := filepath.Join(dir, controlName)
			ln, err := net.Listen("unix", sockPath)
			if err != nil {
				t.Fatal(err)
			}
			ln.(*net.UnixListener).SetUnlinkOnClose(false)
			_ = ln.Close()
			beforeInfo, err := os.Lstat(sockPath)
			if err != nil {
				t.Fatal(err)
			}

			origDial := dialControlSocket
			dialControlSocket = func(string, time.Duration) (net.Conn, error) {
				return nil, tc.err
			}
			t.Cleanup(func() { dialControlSocket = origDial })

			if gotLn, err := listenControl(dir); !errors.Is(err, ErrLegacyOwner) {
				if gotLn != nil {
					_ = gotLn.Close()
				}
				t.Fatalf("listenControl with %s = %v, want ErrLegacyOwner", tc.name, err)
			}
			if err := AddEndpoint(dir, "https://node.test/"); !errors.Is(err, ErrLegacyOwner) {
				t.Fatalf("AddEndpoint with %s = %v, want ErrLegacyOwner", tc.name, err)
			}
			afterInfo, err := os.Lstat(sockPath)
			if err != nil || !os.SameFile(beforeInfo, afterInfo) {
				t.Fatalf("control socket was removed or replaced on %s: %v", tc.name, err)
			}
		})
	}
}

func TestDirLockHeldPastControlClose(t *testing.T) {
	dir := shortDir(t)
	lock, err := lockDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lock.Close() }()

	ln, err := listenControlLocked(lock)
	if err != nil {
		t.Fatal(err)
	}
	// Closing control.sock simulates the shutdown window before DB close completes.
	if err := ln.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(dir, controlName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("control socket still present after close: %v", err)
	}
	if _, err := lockDir(dir); !errors.Is(err, ErrDirLocked) {
		t.Fatalf("lockDir during shutdown window = %v, want ErrDirLocked", err)
	}
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}
	lock2, err := lockDir(dir)
	if err != nil {
		t.Fatalf("lockDir after release failed: %v", err)
	}
	_ = lock2.Close()
}

func TestDirLockRejectsLegacyOwnerWithoutLock(t *testing.T) {
	dir := shortDir(t)
	// Simulate an older Node serving control.sock with no owner.lock.
	legacy, err := net.Listen("unix", filepath.Join(dir, controlName))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = legacy.Close() }()

	_, err = listenControl(dir)
	if !errors.Is(err, ErrLegacyOwner) {
		t.Fatalf("listenControl with legacy owner = %v, want ErrLegacyOwner", err)
	}
	if !strings.Contains(err.Error(), "without a directory lock") {
		t.Fatalf("legacy owner error lacks explanation: %v", err)
	}
	if err := AddEndpoint(dir, "https://node.test/"); !errors.Is(err, ErrLegacyOwner) {
		t.Fatalf("AddEndpoint with legacy owner = %v, want ErrLegacyOwner", err)
	}
}

func TestDirLockRejectsNonSocketControlPath(t *testing.T) {
	dir := shortDir(t)
	fence := filepath.Join(dir, controlName)
	if err := os.Mkdir(fence, 0o700); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(fence, "marker")
	if err := os.WriteFile(marker, []byte("fence"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := listenControl(dir); err == nil {
		t.Fatal("accepted non-socket control path")
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("fence directory was damaged: %v", err)
	}
}

func TestDirLockPathAliasesAndSymlinks(t *testing.T) {
	parent := shortDir(t)
	realDir := filepath.Join(parent, "state")
	if err := os.Mkdir(realDir, 0o700); err != nil {
		t.Fatal(err)
	}
	parentAlias := filepath.Join(shortDir(t), "alias-parent")
	if err := os.Symlink(parent, parentAlias); err != nil {
		t.Fatal(err)
	}
	lock, err := lockDir(realDir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lock.Close() }()

	// Aliases that resolve to the same directory inode must see the lock.
	for _, alias := range []string{
		filepath.Join(parentAlias, "state"),
		filepath.Join(realDir, "."),
		filepath.Join(realDir, "..", "state"),
	} {
		if _, err := lockDir(alias); !errors.Is(err, ErrDirLocked) {
			t.Fatalf("alias %q: err = %v, want ErrDirLocked", alias, err)
		}
	}

	// A terminal symlink to the directory itself must be rejected.
	dirLink := filepath.Join(parent, "state-link")
	if err := os.Symlink(realDir, dirLink); err != nil {
		t.Fatal(err)
	}
	if _, err := lockDir(dirLink); !errors.Is(err, ErrInvalidDir) {
		t.Fatalf("terminal symlink err = %v, want ErrInvalidDir", err)
	}

	// A symlink at owner.lock must be rejected.
	badDir := shortDir(t)
	target := filepath.Join(badDir, "target")
	if err := os.WriteFile(target, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(badDir, ownerLockName)); err != nil {
		t.Fatal(err)
	}
	if _, err := lockDir(badDir); !errors.Is(err, ErrInvalidDir) {
		t.Fatalf("symlink lock file err = %v, want ErrInvalidDir", err)
	}
}

func TestDirLockReleasedAfterProcessCrash(t *testing.T) {
	if dir := os.Getenv("VANDRA_TEST_HOLD_LOCK_DIR"); dir != "" {
		lock, err := lockDir(dir)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		fmt.Println("LOCKED")
		// Wait until killed by the parent test.
		time.Sleep(30 * time.Second)
		_ = lock.Close()
		os.Exit(0)
	}

	dir := shortDir(t)
	cmd := exec.Command(os.Args[0], "-test.run=^TestDirLockReleasedAfterProcessCrash$")
	cmd.Env = append(os.Environ(), "VANDRA_TEST_HOLD_LOCK_DIR="+dir)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()

	line, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil || strings.TrimSpace(line) != "LOCKED" {
		t.Fatalf("child did not acquire lock: %q, %v", line, err)
	}
	if _, err := lockDir(dir); !errors.Is(err, ErrDirLocked) {
		t.Fatalf("parent acquired lock while child alive: %v", err)
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()

	lock, err := lockDir(dir)
	if err != nil {
		t.Fatalf("parent could not acquire lock after SIGKILL: %v", err)
	}
	_ = lock.Close()
	if _, err := os.Lstat(filepath.Join(dir, ownerLockName)); err != nil {
		t.Fatalf("owner.lock should remain on disk: %v", err)
	}
}

func TestHealthIsReadOnlyAndReportsRunner(t *testing.T) {
	dir := shortDir(t)
	ln, err := listenControl(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	stopped := make(chan struct{})
	go func() {
		serveControlWithHealth(ctx, ln, nil, nil, nil, nil, nil, nil, nil, nil, nil, func() HealthInfo {
			return HealthInfo{
				Status:  "ok",
				Runner:  RunnerService,
				Service: "launchd",
				PID:     4242,
				Version: "1.2.3",
				Dir:     resolved(dir),
				Listen:  "127.0.0.1:7878",
			}
		})
		close(stopped)
	}()
	defer func() { _ = ln.Close(); <-stopped }()

	before, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	info, err := Health(dir)
	if err != nil {
		t.Fatal(err)
	}
	if info.Status != "ok" || info.Runner != RunnerService || info.Service != "launchd" || info.PID != 4242 || info.Version != "1.2.3" {
		t.Fatalf("unexpected health: %+v", info)
	}
	after, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(before) != len(after) {
		t.Fatalf("health check mutated directory entries: before=%d after=%d", len(before), len(after))
	}
}

func TestHealthDetectsOlderNodeWithoutHealthRequest(t *testing.T) {
	dir := shortDir(t)
	ln, err := listenControl(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	stopped := make(chan struct{})
	go func() {
		serveControl(ctx, ln, nil, nil, nil, nil, nil, nil, nil, nil, nil)
		close(stopped)
	}()
	defer func() { _ = ln.Close(); <-stopped }()

	info, err := Health(dir)
	if !errors.Is(err, ErrHealthUnsupported) {
		t.Fatalf("err = %v, want ErrHealthUnsupported", err)
	}
	if info.Status != "ok" || info.Runner != "unknown" {
		t.Fatalf("unexpected legacy health info: %+v", info)
	}
}

func TestDirLockRejectsParentSymlinkFlipWithoutDeletingOrCreating(t *testing.T) {
	t.Run("flip during stale socket probe leaves A intact and creates nothing in B", func(t *testing.T) {
		root := shortDir(t)
		dirA := filepath.Join(root, "a", "state")
		dirB := filepath.Join(root, "b", "state")
		if err := os.MkdirAll(dirA, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(dirB, 0o700); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(root, "current")
		if err := os.Symlink(filepath.Join(root, "a"), link); err != nil {
			t.Fatal(err)
		}
		// Leave a socket in A (as a running older Node would).
		sockA := filepath.Join(dirA, controlName)
		oldLn, err := net.Listen("unix", sockA)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = oldLn.Close() }()
		beforeA, err := os.Lstat(sockA)
		if err != nil {
			t.Fatal(err)
		}

		origDial := dialControlSocket
		dialControlSocket = func(string, time.Duration) (net.Conn, error) {
			// Flip parent symlink from a -> b right before dial resolves, returning ENOENT from B.
			_ = os.Remove(link)
			_ = os.Symlink(filepath.Join(root, "b"), link)
			return nil, os.ErrNotExist
		}
		t.Cleanup(func() { dialControlSocket = origDial })

		aliasState := filepath.Join(link, "state")
		if ln, err := listenControl(aliasState); !errors.Is(err, ErrDirMoved) {
			if ln != nil {
				_ = ln.Close()
			}
			t.Fatalf("listenControl after flip = %v, want ErrDirMoved", err)
		}
		// A's socket must remain untouched, and nothing may be created in B.
		afterA, err := os.Lstat(sockA)
		if err != nil || !os.SameFile(beforeA, afterA) {
			t.Fatalf("A's control socket was removed or replaced: %v", err)
		}
		if _, err := os.Lstat(filepath.Join(dirB, controlName)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("unexpected socket created in B: %v", err)
		}
	})

	t.Run("flip after start blocks writes, plugin/exit verify, and close does not unlink B", func(t *testing.T) {
		root := shortDir(t)
		dirA := filepath.Join(root, "a", "state")
		dirB := filepath.Join(root, "b", "state")
		if err := os.MkdirAll(dirA, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(dirB, 0o700); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(root, "current")
		if err := os.Symlink(filepath.Join(root, "a"), link); err != nil {
			t.Fatal(err)
		}
		ln, err := listenControl(filepath.Join(link, "state"))
		if err != nil {
			t.Fatal(err)
		}
		// Put a sentinel file in B where control.sock would be so Close must not unlink it.
		sockB := filepath.Join(dirB, controlName)
		if err := os.WriteFile(sockB, []byte("keep"), 0o600); err != nil {
			t.Fatal(err)
		}

		// Flip parent symlink from a -> b while listener is live.
		if err := os.Remove(link); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(root, "b"), link); err != nil {
			t.Fatal(err)
		}
		if _, err := controlListenerDir(ln); !errors.Is(err, ErrDirMoved) {
			t.Fatalf("controlListenerDir after flip = %v, want ErrDirMoved", err)
		}
		if err := ln.Close(); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Lstat(sockB); err != nil {
			t.Fatalf("Close unlinked file in B: %v", err)
		}
		if _, err := os.Lstat(filepath.Join(dirA, controlName)); err != nil {
			t.Fatalf("A's socket should remain when path moved away: %v", err)
		}
		if _, err := os.Stat(filepath.Join(dirB, "endpoints.json")); !os.IsNotExist(err) {
			t.Fatalf("unexpected endpoints.json created in B: %v", err)
		}
	})
}

type fakePipeListener struct {
	ch     chan net.Conn
	closed chan struct{}
}

func newFakePipeListener() *fakePipeListener {
	return &fakePipeListener{ch: make(chan net.Conn, 4), closed: make(chan struct{})}
}

func (l *fakePipeListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.ch:
		return c, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}

func (l *fakePipeListener) Close() error {
	select {
	case <-l.closed:
	default:
		close(l.closed)
	}
	return nil
}

func (l *fakePipeListener) Addr() net.Addr { return &net.UnixAddr{Name: "pipe", Net: "unix"} }

func TestShutdownWaitsForInFlightControlWriteBeforeUnlock(t *testing.T) {
	ln := newFakePipeListener()
	started := make(chan struct{})
	release := make(chan struct{})
	done := make(chan struct{})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() {
		serveControl(ctx, ln, nil, nil, nil, nil, nil, nil, func() {
			close(started)
			<-release
		}, nil, nil)
		close(done)
	}()

	client, server := net.Pipe()
	defer func() { _ = client.Close() }()
	ln.ch <- server
	if _, err := fmt.Fprintln(client, "endpoints changed"); err != nil {
		t.Fatal(err)
	}
	<-started
	// Stop accepting new connections while the write handler is still in flight.
	_ = ln.Close()
	select {
	case <-done:
		close(release)
		t.Fatal("serveControl returned before in-flight handler finished")
	case <-time.After(80 * time.Millisecond):
	}
	close(release)
	reply, err := bufio.NewReader(client).ReadString('\n')
	if err != nil || strings.TrimSpace(reply) != "ok" {
		t.Fatalf("reply = %q, %v", reply, err)
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("serveControl did not finish after handler completed")
	}
}

func TestExitShutdownWaitsForInFlightControlWriteBeforeUnlock(t *testing.T) {
	ln := newFakePipeListener()
	started := make(chan struct{})
	release := make(chan struct{})
	done := make(chan struct{})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() {
		serveExitControl(ctx, ln, nil, nil, nil, nil, func() {
			close(started)
			<-release
		}, nil)
		close(done)
	}()

	client, server := net.Pipe()
	defer func() { _ = client.Close() }()
	ln.ch <- server
	if _, err := fmt.Fprintln(client, "endpoints changed"); err != nil {
		t.Fatal(err)
	}
	<-started
	_ = ln.Close()
	select {
	case <-done:
		close(release)
		t.Fatal("serveExitControl returned before in-flight handler finished")
	case <-time.After(80 * time.Millisecond):
	}
	close(release)
	reply, err := bufio.NewReader(client).ReadString('\n')
	if err != nil || strings.TrimSpace(reply) != "ok" {
		t.Fatalf("reply = %q, %v", reply, err)
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("serveExitControl did not finish after handler completed")
	}
}

func TestShortAliasSupportsPluginHoldsAndHostedExit(t *testing.T) {
	base := shortDir(t)
	deepParent := filepath.Join(base, strings.Repeat("d", 40), strings.Repeat("e", 40))
	deepState := filepath.Join(deepParent, "state")
	if err := os.MkdirAll(deepState, 0o700); err != nil {
		t.Fatal(err)
	}
	shortLink := filepath.Join(base, "s")
	if err := os.Symlink(deepParent, shortLink); err != nil {
		t.Fatal(err)
	}
	aliasState := filepath.Join(shortLink, "state")
	realDeepState, err := filepath.EvalSymlinks(deepState)
	if err != nil {
		t.Fatal(err)
	}
	if len(filepath.Join(realDeepState, controlName)) <= maxSocketPath {
		t.Fatalf("setup: expanded path should exceed %d bytes: %d", maxSocketPath, len(filepath.Join(realDeepState, controlName)))
	}

	// Main Node control socket keeps the short alias path.
	ln, err := listenControl(aliasState)
	if err != nil {
		t.Fatalf("listenControl via short alias failed: %v", err)
	}
	defer func() { _ = ln.Close() }()
	gotDir, err := controlListenerDir(ln)
	if err != nil || gotDir != aliasState {
		t.Fatalf("controlListenerDir = %q, %v; want short alias %q", gotDir, err, aliasState)
	}

	// Plugin session hold sockets (Claude and pi layout) stay under AF_UNIX limit.
	for _, rel := range []string{
		filepath.Join("agents", "claude", "holds", "0123456789abcdef"),
		filepath.Join("agents", "pi", "holds", "pi", "0123456789abcdef"),
	} {
		sockPath := filepath.Join(gotDir, rel)
		if err := os.MkdirAll(filepath.Dir(sockPath), 0o700); err != nil {
			t.Fatal(err)
		}
		holdLn, err := net.Listen("unix", sockPath)
		if err != nil {
			t.Fatalf("plugin hold socket %q (len %d) failed: %v", sockPath, len(sockPath), err)
		}
		_ = holdLn.Close()
	}

	// Built-in Exit under <short>/exit starts and binds its own control socket.
	exitDir := filepath.Join(gotDir, "exit")
	started := false
	sentinel := errors.New("exit started cleanly")
	err = RunExit(t.Context(), ExitConfig{
		Dir:    exitDir,
		Listen: "127.0.0.1:0",
		Start: func(context.Context) (ExitServices, error) {
			started = true
			return ExitServices{}, sentinel
		},
	})
	if !started || !errors.Is(err, sentinel) {
		t.Fatalf("RunExit via short alias: started=%v err=%v", started, err)
	}
}

func TestRelativeDirStartsUnderADeepWorkingDirectory(t *testing.T) {
	deep := filepath.Join(shortDir(t), strings.Repeat("w", 90))
	if err := os.MkdirAll(filepath.Join(deep, "state"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Chdir(deep)
	if len(filepath.Join(deep, "state", controlName)) <= maxSocketPath {
		t.Fatal("setup: the absolute path should not fit a socket")
	}

	ln, err := listenControl("state")
	if err != nil {
		t.Fatalf("a relative directory that fits was refused: %v", err)
	}
	if second, err := lockDir(filepath.Join(deep, "state")); err == nil {
		_ = second.Close()
		t.Fatal("the absolute path got past the lock")
	} else if !errors.Is(err, ErrDirLocked) {
		t.Fatal(err)
	}
	if err := ln.Close(); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := Join(ctx, JoinConfig{Dir: "state"}, "https://example.invalid"); err == nil || strings.Contains(err.Error(), "too long") {
		t.Fatalf("Join = %v, want it to get past the control socket", err)
	}
}

func TestJoinThroughShortAliasDoesNotFailSocketPathLength(t *testing.T) {
	base := shortDir(t)
	deepParent := filepath.Join(base, strings.Repeat("j", 45), strings.Repeat("k", 45))
	deepState := filepath.Join(deepParent, "state")
	if err := os.MkdirAll(deepState, 0o700); err != nil {
		t.Fatal(err)
	}
	shortLink := filepath.Join(base, "js")
	if err := os.Symlink(deepParent, shortLink); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(deepState, "identity.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	err := Join(ctx, JoinConfig{Dir: filepath.Join(shortLink, "state")}, "https://example.invalid")
	if err == nil {
		t.Fatal("expected Join to stop at guardJoin")
	}
	if strings.Contains(err.Error(), "too long") {
		t.Fatalf("Join via short alias failed with socket path length error: %v", err)
	}
}

func TestStateDBOpensInADirectoryWithAPercentSign(t *testing.T) {
	base := t.TempDir()
	dir, other := filepath.Join(base, "p%20q"), filepath.Join(base, "p q")
	for _, d := range []string{dir, other} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	db, err := openStateDB(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.Exec("CREATE TABLE t (x)"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "node.db")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(other, "node.db")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the database opened in the other directory: %v", err)
	}
}

func TestHostedExitWritesNothingOnceItsDirectoryMoved(t *testing.T) {
	dir := t.TempDir()
	h := &hostedExit{dir: dir, verifyDir: func() error { return ErrDirMoved }}
	if err := h.writeProviders(nil); !errors.Is(err, ErrDirMoved) {
		t.Fatalf("writeProviders = %v, want ErrDirMoved", err)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatalf("directory has %v, %v; want nothing written", entries, err)
	}
}
