//go:build windows

package main

import (
	"bytes"
	"errors"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
)

// createNoWindow keeps a console program the app starts from opening a
// console window.
const createNoWindow = 0x08000000

// node runs the bundled vandra Node, or uses one already running in the
// same directory, and starts it again when it fails. Its callbacks come on
// other goroutines.
type node struct {
	binary, dir, scratch, logs, listen, agents string
	log                                        *slog.Logger
	onLink                                     func(appKey)
	onFailure                                  func(string)

	mu       sync.Mutex
	cmd      *exec.Cmd
	done     chan struct{}
	tether   io.WriteCloser
	stopping bool
	linked   bool
	failures int
	backoff  time.Duration
	network  string // the name of a new Network, for the first start
}

// hidden runs a console program with no window.
func hidden(cmd *exec.Cmd) *exec.Cmd {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow}
	return cmd
}

func (n *node) start(network string) {
	n.mu.Lock()
	if network != "" {
		n.network = network
	}
	// Started again, as after joining another Network, it waits for the
	// new Node's link.
	n.stopping, n.failures, n.backoff, n.linked = false, 0, time.Second, false
	n.mu.Unlock()
	go func() {
		// A Node already serving this directory, such as the service or
		// one run from a terminal, is used rather than replaced.
		if k, ok := n.appKey(); ok {
			n.linkedTo(k)
			return
		}
		n.spawn()
	}()
}

func (n *node) linkedTo(k appKey) {
	n.mu.Lock()
	n.linked, n.network = true, ""
	n.mu.Unlock()
	n.onLink(k)
}

func (n *node) spawn() {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.stopping || n.cmd != nil {
		return
	}
	args := []string{"node", "--dir", n.dir, "--listen", n.listen, "--agents", n.agents,
		"--invite=false", "--log", filepath.Join(n.logs, "node.log"), "--stdin-tether"}
	if n.network != "" {
		args = append(args, "--network-name", n.network)
	}
	if n.scratch != "" {
		args = append(args, "--scratch", n.scratch)
	}
	cmd := hidden(exec.Command(n.binary, args...))
	tether, err := cmd.StdinPipe()
	if err != nil {
		go n.onFailure(err.Error())
		return
	}
	if f := crashLog(n.logs); f != nil {
		cmd.Stderr = f
	}
	if err := cmd.Start(); err != nil {
		go n.onFailure(err.Error())
		return
	}
	if err := protectNode(cmd, tether, guardSetup); err != nil {
		if f, ok := cmd.Stderr.(*os.File); ok {
			_ = f.Close()
		}
		n.log.Error("could not mark the bundled Node as running for Setup", "error", err)
		go n.onFailure("Could not protect the Node from Setup: " + err.Error())
		return
	}
	done := make(chan struct{})
	n.cmd, n.tether, n.done = cmd, tether, done
	started := time.Now()
	go func() {
		_ = cmd.Wait()
		if f, ok := cmd.Stderr.(*os.File); ok {
			_ = f.Close()
		}
		n.ended(cmd, time.Since(started))
		close(done)
	}()
	if !n.linked {
		go n.waitForLink(cmd)
	}
}

// The app mutex must stay held until either the child owns the guard
// or Wait confirms that Setup can safely replace its executable.
func protectNode(cmd *exec.Cmd, tether io.Closer, guard func(*os.Process, string) error) error {
	err := guard(cmd.Process, `Local\Vandra.BundledNode`)
	if err != nil {
		_ = tether.Close()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}
	return err
}

// Setup checks this mutex after the tray app has quit. Give only the
// bundled Node a non-inheritable handle: its agents may outlive it.
func guardSetup(child *os.Process, name string) error {
	guard, err := windows.CreateMutex(nil, false, utf16(name))
	if err != nil && !errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		return err
	}
	defer windows.CloseHandle(guard)
	var copied windows.Handle
	var copyErr error
	if err := child.WithHandle(func(h uintptr) {
		copyErr = windows.DuplicateHandle(windows.CurrentProcess(), guard, windows.Handle(h), &copied, windows.SYNCHRONIZE, false, 0)
	}); err != nil {
		return err
	}
	return copyErr
}

func (n *node) ended(cmd *exec.Cmd, ran time.Duration) {
	n.mu.Lock()
	if n.cmd == cmd {
		n.cmd, n.tether = nil, nil
	}
	if n.stopping {
		n.mu.Unlock()
		return
	}
	if ran > time.Minute {
		n.backoff, n.failures = time.Second, 0
	}
	n.failures++
	if !n.linked && n.failures >= 3 {
		n.mu.Unlock()
		n.onFailure("The Node stopped right after starting.")
		return
	}
	delay := n.backoff
	n.backoff = min(n.backoff*2, 30*time.Second)
	n.mu.Unlock()
	time.AfterFunc(delay, n.spawn)
}

func (n *node) waitForLink(cmd *exec.Cmd) {
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		n.mu.Lock()
		running := n.cmd == cmd
		n.mu.Unlock()
		if !running {
			return
		}
		if k, ok := n.appKey(); ok {
			n.linkedTo(k)
			return
		}
		time.Sleep(250 * time.Millisecond)
	}
}

// appKey asks the Node for the identity this app uses only in memory.
func (n *node) appKey() (appKey, bool) {
	out, err := hidden(exec.Command(n.binary, "app-key", "--dir", n.dir)).Output()
	if err != nil {
		return appKey{}, false
	}
	return parseAppKey(out)
}

// detach reports whether the Node this app started has exited. Its
// agents carry on for the next Node.
func (n *node) detach() bool {
	n.mu.Lock()
	n.stopping = true
	cmd, tether, done := n.cmd, n.tether, n.done
	n.mu.Unlock()
	if cmd == nil {
		return true
	}
	_ = tether.Close()
	return waitForNodeExit(done, cmd.Process.Kill)
}

// crashLog is where the Node's stderr goes: only what escapes its own log,
// such as a crash, so it is cut back rather than rotated.
func crashLog(logs string) *os.File {
	_ = os.MkdirAll(logs, 0o700)
	path := filepath.Join(logs, "node.err")
	if info, err := os.Stat(path); err == nil && info.Size() > 1<<20 {
		_ = os.Remove(path)
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return nil
	}
	return f
}

// runQuiet runs the bundled vandra with args, its output and error.
func runQuiet(binary string, args ...string) ([]byte, []byte, error) {
	var out, errOut bytes.Buffer
	cmd := hidden(exec.Command(binary, args...))
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err := cmd.Run()
	return out.Bytes(), errOut.Bytes(), err
}
