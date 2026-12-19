//go:build !windows

package pi

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCancelingFirstPickerLeavesDiscoveryForTheNext(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PROBE_DIR", dir)
	a := &Agent{Command: filepath.Join(dir, "probe")}
	script := `#!/bin/sh
read -r command
case " $* " in
  *" --no-extensions "*)
    mkdir "$PROBE_DIR/started" || exit 1
    while [ ! -f "$PROBE_DIR/release" ]; do sleep 0.01; done ;;
esac
echo '{"type":"response","id":"v1","success":true,"data":{"models":[]}}'
`
	if err := os.WriteFile(a.Command, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	first := make(chan error, 1)
	go func() { first <- a.DiscoverModels(ctx) }()
	for {
		if _, err := os.Stat(filepath.Join(dir, "started")); err == nil {
			break
		}
		select {
		case err := <-first:
			t.Fatalf("probe ended early: %v", err)
		case <-time.After(10 * time.Millisecond):
		}
	}
	cancel()
	if err := <-first; !errors.Is(err, context.Canceled) {
		t.Fatalf("first probe: %v", err)
	}
	go func() {
		time.Sleep(50 * time.Millisecond)
		if err := os.WriteFile(filepath.Join(dir, "release"), nil, 0600); err != nil {
			t.Error(err)
		}
	}()
	if err := a.DiscoverModels(t.Context()); err != nil {
		t.Fatal(err)
	}
}
