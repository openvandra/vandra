package node

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Bowl42/vandra/internal/app"
)

func TestHostedExitStopsWhenSnapshotCannotRefresh(t *testing.T) {
	dir, err := os.MkdirTemp("", "exit-sync-")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	if err := os.Mkdir(filepath.Join(dir, "keys"), 0700); err != nil {
		t.Fatal(err)
	}
	key := filepath.Join(dir, "source")
	if err := os.WriteFile(key, []byte("synthetic-key"), 0600); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	h := &hostedExit{dir: dir, exe: exe, relays: func() []string { return nil }, restart: make(chan struct{}, 1), providers: func(context.Context) ([]app.ExitProvider, error) {
		return []app.ExitProvider{{Agent: "synthetic", Provider: app.Provider{ID: "synthetic", SecretFile: key}}}, nil
	}}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := h.SetEnabled(ctx, true); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = h.SetEnabled(context.Background(), false) }()
	if _, err := h.Grants(ctx); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(key); err != nil {
		t.Fatal(err)
	}
	if err := h.SyncProviders(ctx, nil); err == nil {
		t.Fatal("missing source secret accepted")
	}
	for {
		if _, err := AskExit(dir, `{"Command":"grants"}`); err != nil {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("child kept serving stale lending material")
		case <-time.After(10 * time.Millisecond):
		}
	}
}

// A device disconnecting during its request's provider sync must neither
// clear the lending material nor have the child restarted.
func TestHostedExitSyncOutlivesADisconnectedCaller(t *testing.T) {
	dir, err := os.MkdirTemp("", "exit-sync-")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	if err := os.Mkdir(filepath.Join(dir, "keys"), 0700); err != nil {
		t.Fatal(err)
	}
	ln, err := listenControl(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			_, _ = bufio.NewReader(io.LimitReader(c, maxControlLine)).ReadString('\n')
			_, _ = c.Write([]byte("ok\n"))
			_ = c.Close()
		}
	}()
	request, disconnect := context.WithCancel(context.Background())
	defer disconnect()
	stopped := false
	var stop context.CancelFunc = func() { stopped = true }
	h := &hostedExit{dir: dir, cancel: func() {}, child: &stop, providers: func(ctx context.Context) ([]app.ExitProvider, error) {
		disconnect()
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return []app.ExitProvider{{Agent: "synthetic", Provider: app.Provider{ID: "synthetic"}}}, nil
	}}
	if err := h.SyncProviders(request, nil); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "providers.json")); err != nil || !bytes.Contains(b, []byte("synthetic")) {
		t.Fatalf("the disconnect cleared the lent providers: %s, %v", b, err)
	}
	if stopped {
		t.Fatal("the disconnect restarted the Exit")
	}
}

type lateSync struct{}

// A sync that fails only after the child it began with has gone, and
// another has started, must not stop that other child.
func TestALateSyncFailureLeavesTheNextChildServing(t *testing.T) {
	dir, err := os.MkdirTemp("", "exit-sync-")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	if err := os.Mkdir(filepath.Join(dir, "keys"), 0700); err != nil {
		t.Fatal(err)
	}
	key := filepath.Join(dir, "source")
	if err := os.WriteFile(key, []byte("synthetic-key"), 0600); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	var starts atomic.Int32
	entered, release := make(chan struct{}), make(chan struct{})
	h := &hostedExit{dir: dir, exe: exe, relays: func() []string { return nil }, restart: make(chan struct{}, 1)}
	h.providers = func(ctx context.Context) ([]app.ExitProvider, error) {
		if ctx.Value(lateSync{}) != nil {
			close(entered)
			<-release
		} else {
			starts.Add(1)
		}
		return []app.ExitProvider{{Agent: "synthetic", Provider: app.Provider{ID: "synthetic", SecretFile: key}}}, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	answers := func(up bool) {
		t.Helper()
		for {
			_, err := AskExit(dir, `{"Command":"grants"}`)
			if (err == nil) == up {
				return
			}
			if ctx.Err() != nil {
				t.Fatalf("child up %v: %v", !up, err)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	if err := h.SetEnabled(ctx, true); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = h.SetEnabled(context.Background(), false) }()
	answers(true)
	synced := make(chan error, 1)
	go func() { synced <- h.SyncProviders(context.WithValue(ctx, lateSync{}, true), nil) }()
	<-entered
	// The first child goes and the next starts while the sync waits.
	h.restart <- struct{}{}
	answers(false)
	answers(true)
	// The sync then fails, its source key gone.
	if err := os.Remove(key); err != nil {
		t.Fatal(err)
	}
	close(release)
	if err := <-synced; err == nil {
		t.Fatal("missing source secret accepted")
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := AskExit(dir, `{"Command":"grants"}`); err != nil {
			t.Fatalf("the late failure stopped the next child: %v", err)
		}
		time.Sleep(50 * time.Millisecond)
	}
	if n := starts.Load(); n != 2 {
		t.Fatalf("children started: %d, want 2", n)
	}
}
