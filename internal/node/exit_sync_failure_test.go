package node

import (
	"context"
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
