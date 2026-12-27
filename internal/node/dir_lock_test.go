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

	ln, err := listenControlLocked(dir, lock)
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

func TestDirLockPinsDirectoryAcrossParentSymlinkFlip(t *testing.T) {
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
	defer func() { _ = ln.Close() }()

	// Flip parent symlink from a -> b while listener is live.
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "b"), link); err != nil {
		t.Fatal(err)
	}
	if err := applyEndpointChange(controlListenerDir(ln), "https://only-a.test/", false); err != nil {
		t.Fatal(err)
	}
	epA, err := Endpoints(dirA)
	if err != nil || len(epA) != 1 {
		t.Fatalf("dirA endpoints = %v, %v; want 1 entry", epA, err)
	}
	epB, err := Endpoints(dirB)
	if err != nil || len(epB) != 0 {
		t.Fatalf("dirB endpoints = %v, %v; want empty (must not bleed into B)", epB, err)
	}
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

func TestDirLockShortAliasAllowsLongCanonicalDir(t *testing.T) {
	base := shortDir(t)
	deepParent := filepath.Join(base, strings.Repeat("d", 45), strings.Repeat("e", 45))
	deepState := filepath.Join(deepParent, "state")
	if err := os.MkdirAll(deepState, 0o700); err != nil {
		t.Fatal(err)
	}
	otherParent := filepath.Join(base, "other")
	otherState := filepath.Join(otherParent, "state")
	if err := os.MkdirAll(otherState, 0o700); err != nil {
		t.Fatal(err)
	}
	shortLink := filepath.Join(base, "s")
	if err := os.Symlink(deepParent, shortLink); err != nil {
		t.Fatal(err)
	}
	aliasState := filepath.Join(shortLink, "state")
	if len(filepath.Join(aliasState, controlName)) > maxSocketPath {
		t.Fatalf("test setup error: alias socket path too long: %d", len(filepath.Join(aliasState, controlName)))
	}
	realDeepState, err := filepath.EvalSymlinks(deepState)
	if err != nil {
		t.Fatal(err)
	}
	if len(filepath.Join(realDeepState, controlName)) <= maxSocketPath {
		t.Fatalf("test setup error: canonical socket path not > %d: %d", maxSocketPath, len(filepath.Join(realDeepState, controlName)))
	}

	ln, err := listenControl(aliasState)
	if err != nil {
		t.Fatalf("listenControl via short alias failed: %v", err)
	}
	if got := controlListenerDir(ln); got != realDeepState {
		_ = ln.Close()
		t.Fatalf("controlListenerDir = %q, want canonical %q", got, realDeepState)
	}
	// Flip short symlink from deepParent -> otherParent while running.
	if err := os.Remove(shortLink); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(otherParent, shortLink); err != nil {
		t.Fatal(err)
	}
	// Endpoint writes and Close cleanup must still target deepState, never otherState.
	if err := applyEndpointChange(controlListenerDir(ln), "https://deep.test/", false); err != nil {
		t.Fatal(err)
	}
	if err := ln.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(deepState, controlName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("control.sock not removed from locked canonical dir: %v", err)
	}
	if ep, err := Endpoints(deepState); err != nil || len(ep) != 1 {
		t.Fatalf("deepState endpoints = %v, %v", ep, err)
	}
	if ep, err := Endpoints(otherState); err != nil || len(ep) != 0 {
		t.Fatalf("otherState endpoints = %v, %v", ep, err)
	}
}

func TestDirLockRelativeDirBecomesAbsolute(t *testing.T) {
	base := shortDir(t)
	sub := filepath.Join(base, "relstate")
	if err := os.Mkdir(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(base); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(wd) })

	lock, err := lockDir("relstate")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lock.Close() }()
	if !filepath.IsAbs(lock.Dir()) {
		t.Fatalf("lock.Dir() = %q, want absolute path", lock.Dir())
	}
}

func TestDirLockTooLongWhenBothCanonicalAndRequestedExceedBound(t *testing.T) {
	base := shortDir(t)
	deep := filepath.Join(base, strings.Repeat("x", 50), strings.Repeat("y", 50), "state")
	if err := os.MkdirAll(deep, 0o700); err != nil {
		t.Fatal(err)
	}
	if ln, err := listenControl(deep); err == nil || !strings.Contains(err.Error(), "too long") {
		if ln != nil {
			_ = ln.Close()
		}
		t.Fatalf("expected too-long error for unaliased deep dir, got %v", err)
	}
}

func TestExitStartReceivesLockedDirAfterParentSymlinkFlip(t *testing.T) {
	root := shortDir(t)
	dirA := filepath.Join(root, "a", "exit")
	dirB := filepath.Join(root, "b", "exit")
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
	sentinel := errors.New("stop after start check")
	err := RunExit(t.Context(), ExitConfig{
		Dir:    filepath.Join(link, "exit"),
		Listen: "127.0.0.1:0",
		Start: func(_ context.Context, lockedDir string) (ExitServices, error) {
			// Flip parent symlink from a -> b before Start writes into lockedDir.
			_ = os.Remove(link)
			_ = os.Symlink(filepath.Join(root, "b"), link)
			if wErr := os.WriteFile(filepath.Join(lockedDir, "from-start"), []byte("ok"), 0o600); wErr != nil {
				return ExitServices{}, wErr
			}
			return ExitServices{}, sentinel
		},
	})
	if !errors.Is(err, sentinel) {
		t.Fatalf("RunExit err = %v, want sentinel", err)
	}
	if _, err := os.Stat(filepath.Join(dirA, "from-start")); err != nil {
		t.Fatalf("Start did not write to locked dir A: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dirB, "from-start")); !os.IsNotExist(err) {
		t.Fatalf("Start leaked file into dir B: %v", err)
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
	// Pre-populate identity.json so guardJoin stops cleanly after lock + control bind
	// without making any network calls.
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
