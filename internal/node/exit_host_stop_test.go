package node

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app"
)

// lockedLog is a log a child's watcher and the test both use.
type lockedLog struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// waitLogged waits for the log to hold every part on one line.
func waitLogged(t *testing.T, ctx context.Context, log *lockedLog, parts ...string) {
	t.Helper()
	for {
		for _, line := range strings.Split(log.String(), "\n") {
			found := true
			for _, part := range parts {
				found = found && strings.Contains(line, part)
			}
			if found {
				return
			}
		}
		if ctx.Err() != nil {
			t.Fatalf("not logged %q in:\n%s", parts, log.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// Each time a child stops, the Node's log says why: what stopped it and
// how it exited, a warning but for the Exit being turned off.
func TestHostedExitLogsWhyEachChildStopped(t *testing.T) {
	dir, err := os.MkdirTemp("", "host-exit-")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	child := filepath.Join(dir, "exit")
	if err := os.MkdirAll(filepath.Join(child, "keys"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := writeFile(filepath.Join(child, "providers.json"), []byte("[]")); err != nil {
		t.Fatal(err)
	}
	exe, _ := os.Executable()
	logged := &lockedLog{}
	h := &hostedExit{dir: child, exe: exe, relays: func() []string { return nil }, restart: make(chan struct{}, 1), log: slog.New(slog.NewTextHandler(logged, nil))}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	defer func() { _ = h.SetEnabled(context.Background(), false) }()
	if err := h.SetEnabled(ctx, true); err != nil {
		t.Fatal(err)
	}
	childUp(t, ctx, child, true)
	h.restart <- struct{}{}
	waitLogged(t, ctx, logged, "level=WARN", `msg="Exit stopped"`, `reason="a restart was asked for"`, "exit=", "pid=")
	childUp(t, ctx, child, true)
	if err := h.SetEnabled(ctx, false); err != nil {
		t.Fatal(err)
	}
	waitLogged(t, ctx, logged, "level=INFO", `msg="Exit stopped"`, `reason="the Node turned its Exit off"`)
}

// lateChild answers every control request but reload, which it lets go
// unanswered, as a child too busy to take a refresh, unless refusal is
// set: then it refuses it, with that, or for "answer" takes it.
func lateChild(t *testing.T, dir string, refusal *atomic.Value) {
	t.Helper()
	ln, err := listenControl(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			line, _ := bufio.NewReader(io.LimitReader(c, maxControlLine)).ReadString('\n')
			switch why, _ := refusal.Load().(string); {
			case !strings.Contains(line, `"reload"`) || why == "answer":
				_, _ = c.Write([]byte("ok\n"))
			case why != "":
				_, _ = c.Write([]byte("error: " + why + "\n"))
			}
			_ = c.Close()
		}
	}()
}

// stoppedChild is a child's stop, recording why.
type stoppedChild struct {
	mu    sync.Mutex
	cause error
}

func (s *stoppedChild) stop(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cause == nil {
		s.cause = err
	}
}

func (s *stoppedChild) why() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cause
}

// A child that does not answer a refresh in time is kept lending, as a
// restart would end every run it answers, but no longer than
// unrefreshedLimit from when that refresh began, whether or not another
// sync ends meanwhile; one asked to drop material found unreadable, or
// that refuses a refresh, is stopped at once. Either way the log says
// why. A refresh failing only after its child has gone leaves the next
// one be.
func TestHostedExitKeepsAChildThatAnswersARefreshLate(t *testing.T) {
	wait, limit := askWait, unrefreshedLimit
	askWait, unrefreshedLimit = 300*time.Millisecond, 2*time.Second
	defer func() { askWait, unrefreshedLimit = wait, limit }()
	dir, err := os.MkdirTemp("", "exit-late-")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	if err := os.Mkdir(filepath.Join(dir, "keys"), 0o700); err != nil {
		t.Fatal(err)
	}
	refusal := &atomic.Value{}
	lateChild(t, dir, refusal)
	logged := &lockedLog{}
	unreadable := false
	child := &stoppedChild{}
	stop := context.CancelCauseFunc(child.stop)
	h := &hostedExit{dir: dir, cancel: func(error) {}, child: &stop, log: slog.New(slog.NewTextHandler(logged, nil)), providers: func(context.Context) ([]app.ExitProvider, error) {
		if unreadable {
			return nil, errors.New("synthetic unreadable key")
		}
		return nil, nil
	}}
	began := time.Now()
	if err := h.SyncProviders(context.Background(), nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("an unanswered reload: %v", err)
	}
	if err := child.why(); err != nil {
		t.Fatalf("a refresh answered late stopped the child: %v", err)
	}
	if !strings.Contains(logged.String(), "did not answer a refresh in time") || !strings.Contains(logged.String(), "stage=reload") {
		t.Fatalf("not logged:\n%s", logged.String())
	}
	for child.why() == nil {
		if time.Since(began) > unrefreshedLimit+5*time.Second {
			t.Fatal("a child unanswering past the limit kept lending")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if took := time.Since(began); took < unrefreshedLimit {
		t.Fatalf("stopped after %v, before the limit", took)
	}
	if !strings.Contains(child.why().Error(), "has not answered a refresh") || !strings.Contains(logged.String(), "it has not answered a refresh for too long") {
		t.Fatalf("not logged: %v\n%s", child.why(), logged.String())
	}

	unreadable = true
	child = &stoppedChild{}
	stop = child.stop
	if err := h.SyncProviders(context.Background(), nil); err == nil {
		t.Fatal("an unanswered reload of cleared material succeeded")
	}
	if err := child.why(); err == nil || !strings.Contains(err.Error(), "could not be refreshed") {
		t.Fatalf("a child not confirmed to drop unreadable material kept lending: %v", err)
	}

	unreadable = false
	refusal.Store("exit provider dialect unavailable")
	child = &stoppedChild{}
	stop = child.stop
	if err := h.SyncProviders(context.Background(), nil); err == nil {
		t.Fatal("a refused reload succeeded")
	}
	if err := child.why(); err == nil || !strings.Contains(err.Error(), "dialect unavailable") {
		t.Fatalf("a child refusing a refresh kept lending: %v", err)
	}

	// A child that answers a refresh in the end is no longer timed.
	refusal.Store("")
	child = &stoppedChild{}
	stop = child.stop
	if err := h.SyncProviders(context.Background(), nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("an unanswered reload: %v", err)
	}
	refusal.Store("answer")
	if err := h.SyncProviders(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	time.Sleep(unrefreshedLimit + 500*time.Millisecond)
	if err := child.why(); err != nil {
		t.Fatalf("a child that took a refresh was stopped for one it had not: %v", err)
	}

	// The child the sync began with stops while it waits, and the next
	// starts: the late failure neither stops nor times the next.
	refusal.Store("")
	child = &stoppedChild{}
	stop = child.stop
	next := &stoppedChild{}
	nextStop := context.CancelCauseFunc(next.stop)
	h.providers = func(context.Context) ([]app.ExitProvider, error) {
		h.mu.Lock()
		h.child = &nextStop
		h.mu.Unlock()
		return nil, nil
	}
	if err := h.SyncProviders(context.Background(), nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("an unanswered reload: %v", err)
	}
	h.mu.Lock()
	timed := h.unrefreshed != nil
	h.mu.Unlock()
	if timed {
		t.Fatal("a late failure of a child gone is timed against the next")
	}
	time.Sleep(unrefreshedLimit + 500*time.Millisecond)
	if child.why() != nil || next.why() != nil {
		t.Fatalf("a late failure of a child gone stopped one: %v, %v", child.why(), next.why())
	}
}
