package node

import (
	"bufio"
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/exit"
)

type syncKey struct{}

// A child stopped while a provider sync is asking for the next one must
// not hold that sync and the Exit's restart waiting on each other: the
// Exit comes back, and the sync is answered by it.
func TestHostedExitComesBackFromARestartDuringASync(t *testing.T) {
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
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	h := &hostedExit{dir: child, exe: exe, relays: func() []string { return nil }, restart: make(chan struct{}, 1)}
	answers := func(up bool) {
		t.Helper()
		for {
			_, err := AskExit(child, `{"command":"status"}`)
			if (err == nil) == up {
				return
			}
			if ctx.Err() != nil {
				t.Fatalf("child up %v: %v", !up, err)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	restart := func() {
		t.Helper()
		h.restart <- struct{}{}
		answers(false)
	}
	first := true
	h.policy = func(c context.Context) []exit.LendingPolicy {
		if c.Value(syncKey{}) != nil && first {
			first = false
			// The child the sync began with stops, and so does the next,
			// started while the sync holds the policy turn.
			restart()
			answers(true)
			restart()
		}
		return nil
	}
	defer func() { _ = h.SetEnabled(context.Background(), false) }()
	if err := h.SetEnabled(ctx, true); err != nil {
		t.Fatal(err)
	}
	answers(true)
	synced := make(chan error, 1)
	go func() { synced <- h.SyncProviders(context.WithValue(context.Background(), syncKey{}, true), nil) }()
	select {
	case err := <-synced:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("the sync and the Exit's restart wait on each other")
	}
	if _, err := h.ask(ctx, ExitRequest{Command: "status"}); err != nil {
		t.Fatalf("the Exit did not come back: %v", err)
	}
}

// A child still starting listens on its socket before it answers there;
// a request it lets time out is asked again rather than failed, which
// would restart the child, and the next, for as long as starting takes.
func TestHostedExitWaitsForAStartingChild(t *testing.T) {
	dir, err := os.MkdirTemp("", "host-exit-")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	ln, err := listenControl(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	go func() {
		for attempt := 0; attempt < 2; attempt++ {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			defer func() { _ = c.Close() }()
			_ = c.SetDeadline(time.Now().Add(2 * controlTimeout))
			r := bufio.NewReader(io.LimitReader(c, maxControlLine))
			if _, err := r.ReadString('\n'); err != nil {
				return
			}
			if attempt == 0 {
				// Let the client time out and close before answering its retry.
				_, _ = r.ReadByte()
				continue
			}
			_, _ = c.Write([]byte("ok\n"))
		}
	}()
	h := &hostedExit{dir: dir, cancel: func(error) {}}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if answer, err := h.ask(ctx, ExitRequest{Command: "name", Name: "Synthetic Node"}); err != nil || answer != "ok" {
		t.Fatalf("%q, %v", answer, err)
	}
}
