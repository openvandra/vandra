package main

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/openvandra/vandra/internal/bridge"
)

func TestExitReloadFailureDropsPreviousProviders(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires Unix fixture permissions")
	}
	dir := privateExitDir(t)
	key := filepath.Join(dir, "key")
	if err := os.WriteFile(key, []byte("synthetic-key"), 0600); err != nil {
		t.Fatal(err)
	}
	e := &exitEngines{providers: []exitProvider{{Agent: "codex", Provider: bridge.Provider{ID: "synthetic", SecretFile: key}}}}
	if _, err := e.Resolve(context.Background(), "codex", "synthetic"); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "providers.json")
	if err := os.WriteFile(path, []byte("invalid"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := e.reload(path); err == nil {
		t.Fatal("invalid refresh accepted")
	}
	if _, err := e.Resolve(context.Background(), "codex", "synthetic"); err == nil {
		t.Fatal("failed refresh retained lending authority")
	}
}
