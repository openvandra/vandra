//go:build linux || darwin

package claude

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app/internal/bridgeconv"
	"github.com/openvandra/vandra/internal/apppb"
)

// A slow read must neither block the pool nor authorize a snapshot from
// a run that was removed during the read.
func TestPoolFreeDuringPrefixRead(t *testing.T) {
	for _, kind := range []string{"fork", "branch"} {
		t.Run(kind, func(t *testing.T) {
			a := newKeptTestAgent(t)
			first := &apppb.BridgeTurn{Items: []*apppb.BridgeItem{user("first")}}
			next := &apppb.BridgeTurn{Items: []*apppb.BridgeItem{user("first"), assistant("ok"), user("next")}}
			settings := bridgeconv.Settings(first)
			data := []byte("prefix\n")
			parent, _ := registerSyntheticKeptRun(t, a, "group", settings, first, nil, nil, apppb.BridgeStopReason_BRIDGE_STOP_REASON_END, data, nil)
			path := filepath.Join(parent.project, parent.claude+".jsonl")
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			if err := syscall.Mkfifo(path, 0600); err != nil {
				t.Fatal(err)
			}
			accepted := make(chan bool, 1)
			go func() {
				if kind == "fork" {
					accepted <- a.fork("group", "", settings, next) != nil
				} else {
					accepted <- a.branch("group", "", settings, next) != nil
				}
			}()
			var writer *os.File
			deadline := time.Now().Add(5 * time.Second)
			for {
				f, err := os.OpenFile(path, os.O_WRONLY|syscall.O_NONBLOCK, 0)
				if err == nil {
					writer = f
					break
				}
				if time.Now().After(deadline) {
					t.Fatal(err)
				}
				time.Sleep(time.Millisecond)
			}
			defer func() { _ = writer.Close() }()
			removed := make(chan struct{})
			go func() { a.bridgeRuns().Drop("test", func(r *run) bool { return r == parent }); close(removed) }()
			select {
			case <-removed:
			case <-time.After(5 * time.Second):
				t.Fatal("pool lock held across transcript read")
			}
			if _, err := writer.Write(data); err != nil {
				t.Fatal(err)
			}
			if <-accepted {
				t.Fatal("used a run that left the pool")
			}
			if _, err := os.Stat(path); !os.IsNotExist(err) {
				t.Fatal("retained temporary directory")
			}
		})
	}
}
