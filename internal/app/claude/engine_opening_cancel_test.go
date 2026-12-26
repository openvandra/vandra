package claude

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/apppb"
	"github.com/openvandra/vandra/internal/bridge"
)

// Signal when the second caller starts waiting on a shared result.
type openingWaiter struct {
	context.Context
	waiting chan struct{}
	once    sync.Once
}

func (w *openingWaiter) Done() <-chan struct{} {
	w.once.Do(func() { close(w.waiting) })
	return w.Context.Done()
}

// The fake CLI pauses in initialization. Its TCP connection stays open
// until it exits, independently of the probe's temporary files.
func TestEngineOpeningCancellation(t *testing.T) {
	for _, mode := range []string{"initiator", "waiter", "deadline", "all", "replacement", "shutdown", "init_exit", "init_timeout"} {
		t.Run(mode, func(t *testing.T) {
			a := newEngine(t)
			root, err := engineRoot(a.Engine)
			if err != nil {
				t.Fatal(err)
			}
			if mode == "init_timeout" {
				defer func(d time.Duration) { primeWait = d }(primeWait)
				primeWait = time.Second
			}
			var logs bytes.Buffer
			defer slog.SetDefault(slog.Default())
			slog.SetDefault(slog.New(bridge.FilterDiagnostics(slog.NewTextHandler(&logs, nil))))
			l, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = l.Close() }()
			t.Setenv("FAKE_INIT_GATE", l.Addr().String())
			ctx, stop := context.WithTimeout(t.Context(), 6*time.Second)
			var callers sync.WaitGroup
			defer func() {
				stop()
				callers.Wait()
				a.Close()
			}()
			ask := func(c context.Context) <-chan error {
				ch := make(chan error, 1)
				callers.Go(func() {
					o, err := a.openingFor(c, nil, &apppb.BridgeTurn{}, "claude-fake", root)
					if err == nil && o == nil {
						err = errors.New("missing opening")
					}
					ch <- err
				})
				return ch
			}
			expect := func(ch <-chan error, want error) {
				t.Helper()
				select {
				case got := <-ch:
					if !errors.Is(got, want) {
						t.Errorf("got %v, want %v", got, want)
					}
				case <-time.After(time.Second):
					t.Fatal("caller blocked behind a paused probe")
				}
			}
			first, cancelFirst := context.WithCancel(ctx)
			defer cancelFirst()
			leader := ask(first)
			_ = l.(*net.TCPListener).SetDeadline(time.Now().Add(4 * time.Second))
			conn, err := l.Accept()
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = conn.Close() }()
			if mode != "replacement" {
				_ = l.Close() // A second probe cannot pass initialization.
			}
			release := func() { _, _ = conn.Write([]byte{1}) }
			var reason string
			switch mode {
			case "init_exit", "init_timeout":
				reason = "probe_timeout"
				if mode == "init_exit" {
					reason = "probe_exit"
					_, _ = conn.Write([]byte{0})
				}
				select {
				case err := <-leader:
					if err == nil || ctx.Err() != nil {
						t.Fatal("expected a probe failure before the caller's deadline")
					}
				case <-time.After(3 * time.Second):
					t.Fatal("probe deadline did not cover initialization")
				}
			case "shutdown":
				a.Close()
				expect(leader, context.Canceled)
			default:
				var second context.Context
				var cancelSecond context.CancelFunc
				if mode == "deadline" {
					second, cancelSecond = context.WithTimeout(ctx, 150*time.Millisecond)
				} else {
					second, cancelSecond = context.WithCancel(ctx)
				}
				defer cancelSecond()
				w := &openingWaiter{Context: second, waiting: make(chan struct{})}
				other := ask(w)
				select {
				case <-w.waiting:
				case <-time.After(time.Second):
					t.Error("waiter never observed its cancellation channel")
				}
				switch mode {
				case "initiator":
					cancelFirst()
					expect(leader, context.Canceled)
					release()
					expect(other, nil)
				case "waiter", "deadline":
					if mode == "waiter" {
						cancelSecond()
						expect(other, context.Canceled)
					} else {
						expect(other, context.DeadlineExceeded)
					}
					release()
					expect(leader, nil)
				case "all", "replacement":
					cancelFirst()
					cancelSecond()
					expect(leader, context.Canceled)
					expect(other, context.Canceled)
					if mode == "replacement" {
						// Ask again before waiting for the abandoned probe to exit.
						next := ask(ctx)
						fresh, err := l.Accept()
						if err != nil {
							t.Fatalf("no replacement probe: %v", err)
						}
						defer func() { _ = fresh.Close() }()
						_ = l.Close()
						if _, err := fresh.Write([]byte{1}); err != nil {
							t.Fatal(err)
						}
						expect(next, nil)
					}
				}
			}
			_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
			if _, err := conn.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
				t.Fatalf("probe process still connected: %v", err)
			}
			for _, pattern := range []string{"vandra-prime-*", "work/*"} {
				deadline := time.Now().Add(time.Second)
				for {
					if files, _ := filepath.Glob(filepath.Join(root, pattern)); len(files) == 0 {
						break
					}
					if time.Now().After(deadline) {
						t.Fatal("probe left a temporary directory")
					}
					time.Sleep(5 * time.Millisecond)
				}
			}
			a.Close()
			if reason == "" && strings.Contains(logs.String(), "bridge opening failed") {
				t.Error("caller cancellation logged as an engine failure")
			}
			if reason != "" && !strings.Contains(logs.String(), "reason="+reason) {
				t.Errorf("missing diagnostic %s", reason)
			}
		})
	}
}

func TestEngineOpeningRestoresRoot(t *testing.T) {
	a := newEngine(t)
	root, err := engineRoot(a.Engine)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(root); err != nil {
		t.Fatal(err)
	}
	if _, err := a.openingFor(t.Context(), nil, &apppb.BridgeTurn{}, "claude-fake", root); err != nil {
		t.Fatal(err)
	}
}

func TestEngineOptionalSnapshotDetails(t *testing.T) {
	for _, key := range []string{"shell", "osVersion"} {
		s := map[string]any{"workingDirectory": "/probe", "platform": "linux", "isGitRepo": false, "isWorktree": false, "additionalWorkingDirectories": []any{}, "shell": "sh", "osVersion": "Linux"}
		delete(s, key)
		if !validEngineSnapshot(s) {
			t.Errorf("missing %s rejected", key)
		}
		s[key] = nil
		if !validEngineSnapshot(s) {
			t.Errorf("null %s rejected", key)
		}
		s[key] = false
		if validEngineSnapshot(s) {
			t.Errorf("invalid %s accepted", key)
		}
	}
}
