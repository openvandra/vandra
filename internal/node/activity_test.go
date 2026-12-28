package node

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestActivityInfoBusyAndSummary(t *testing.T) {
	idle := ActivityInfo{Known: true}
	if idle.Busy() || idle.Summary() != "" {
		t.Fatalf("idle activity = %+v, Busy=%v Summary=%q", idle, idle.Busy(), idle.Summary())
	}

	busy := ActivityInfo{
		Known:           true,
		Turns:           2,
		Background:      1,
		AgentOperations: 1,
		Terminals:       3,
		ExitRuns:        1,
		Updating:        true,
	}
	if !busy.Busy() {
		t.Fatal("busy.Busy() = false, want true")
	}
	got := busy.Summary()
	for _, want := range []string{
		"2 active turns",
		"1 session with background tasks",
		"1 agent install/update",
		"3 open terminals",
		"1 hosted Exit run",
		"a Node update in progress",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("Summary() = %q, missing %q", got, want)
		}
	}
}

func TestActivityControlSocketIsReadOnlyAndDetectsOlderNode(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "va")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })

	ln, err := listenControl(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		serveControlWithProbes(ctx, ln, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, func(context.Context) ActivityInfo {
			return ActivityInfo{Known: true, Turns: 1, Terminals: 2}
		})
	}()
	t.Cleanup(func() {
		cancel()
		_ = ln.Close()
		<-done
	})

	info, err := Activity(dir)
	if err != nil {
		t.Fatalf("Activity: %v", err)
	}
	if !info.Known || info.Turns != 1 || info.Terminals != 2 || !info.Busy() {
		t.Fatalf("Activity = %+v", info)
	}
	for _, forbidden := range []string{"app-device.json", "roster.json", "identity.json", "node.db"} {
		if _, err := os.Stat(filepath.Join(dir, forbidden)); !os.IsNotExist(err) {
			t.Fatalf("Activity created %s", forbidden)
		}
	}

	// An older Node without the activity handler returns ErrActivityUnsupported.
	oldDir, err := os.MkdirTemp("/tmp", "vao")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(oldDir) })
	oldLn, err := listenControl(oldDir)
	if err != nil {
		t.Fatal(err)
	}
	oldCtx, oldCancel := context.WithCancel(context.Background())
	oldDone := make(chan struct{})
	go func() {
		defer close(oldDone)
		serveControl(oldCtx, oldLn, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	}()
	t.Cleanup(func() {
		oldCancel()
		_ = oldLn.Close()
		<-oldDone
	})

	_, err = Activity(oldDir)
	if err != ErrActivityUnsupported {
		t.Fatalf("older Node Activity err = %v, want ErrActivityUnsupported", err)
	}
}
