package node

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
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
	h := &hostedExit{dir: dir, cancel: func() {}, restart: make(chan struct{}, 1), providers: func(ctx context.Context) ([]app.ExitProvider, error) {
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
	if len(h.restart) != 0 {
		t.Fatal("the disconnect restarted the Exit")
	}
}
