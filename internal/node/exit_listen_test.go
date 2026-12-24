package node

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestExitReplacesOccupiedSavedPort(t *testing.T) {
	occupied, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = occupied.Close() }()
	dir := t.TempDir()
	path := filepath.Join(dir, "listen")
	if err := writeFile(path, []byte(occupied.Addr().String())); err != nil {
		t.Fatal(err)
	}
	ln, err := listenExit(dir, "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	fresh := ln.Addr().String()
	if fresh == occupied.Addr().String() {
		t.Fatal("occupied address reused")
	}
	saved, err := os.ReadFile(path)
	if err != nil || string(saved) != fresh {
		t.Fatalf("fresh endpoint not saved: %s %v", saved, err)
	}
	_ = ln.Close()
	restored, err := listenExit(dir, "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = restored.Close() }()
	if restored.Addr().String() != fresh {
		t.Fatal("free saved address not retained")
	}
}

func TestExitHostReportsOnlyBoundedListenerDiagnostics(t *testing.T) {
	e := &exitHostErrors{}
	_, _ = e.Write([]byte(strings.Repeat("native agent diagnostic\n", 1000)))
	_, _ = e.Write([]byte("vandra: exit listener: code=tls PRIVATE\nexit listener: PRIVATE\n"))
	if e.listenerFailure() != "" {
		t.Fatal("untrusted listener detail accepted")
	}
	_, _ = e.Write([]byte("vandra: exit listener: code=in_use\n"))
	if len(e.tail) > 4096 || e.listenerFailure() != "exit listener: code=in_use" {
		t.Fatalf("listener status: %q", e.listenerFailure())
	}
}

func TestHostedExitReportsListenFailure(t *testing.T) {
	dir, err := os.MkdirTemp("", "exit-listen-")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	if err := writeFile(filepath.Join(dir, "listen"), []byte("127.0.0.1:not-a-port")); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	h := &hostedExit{dir: dir, exe: exe, relays: func() []string { return nil }}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := h.SetEnabled(ctx, true); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = h.SetEnabled(context.Background(), false) }()
	if _, err := h.Grants(ctx); err == nil || !strings.Contains(err.Error(), "exit listener:") {
		t.Fatalf("missing listener status: %v", err)
	}
}
