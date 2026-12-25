//go:build !windows

package app

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app/internal/testwait"
)

func TestWaitSlotsOnFailure(t *testing.T) {
	const key = "VANDRA_TEST_WAIT_FAILURE"
	if mode := os.Getenv(key); mode != "" {
		var groups []int
		t.Cleanup(func() {
			for _, id := range groups {
				if syscall.Kill(-id, 0) != syscall.ESRCH {
					return
				}
			}
			fmt.Println("cleanup complete")
		})
		_, groups = fillWaitSlots(t)
		for _, id := range groups {
			fmt.Printf("wait-group=%d\n", id)
		}
		if mode == "kill" {
			_ = syscall.Kill(os.Getpid(), syscall.SIGKILL)
		}
		t.Fatal("intentional failure with full wait slots")
	}
	// Exercise the nested socket path even on runners with a short TMPDIR.
	t.Setenv("TMPDIR", t.TempDir())
	for _, mode := range []string{"fatal", "kill"} {
		t.Run(mode, func(t *testing.T) {
			// Keep socket paths short and own even the files left by SIGKILL.
			dir, err := os.MkdirTemp("/tmp", "wf")
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = os.RemoveAll(dir) }()
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestWaitSlotsOnFailure$")
			cmd.Env = append(os.Environ(), key+"="+mode, "TMPDIR="+dir)
			out, err := cmd.CombinedOutput()
			var groups []int
			for line := range strings.Lines(string(out)) {
				if v, ok := strings.CutPrefix(line, "wait-group="); ok {
					id, err := strconv.Atoi(strings.TrimSpace(v))
					if err != nil || id <= 1 {
						t.Fatalf("bad group: %s", line)
					}
					groups = append(groups, id)
				}
			}
			testwait.CheckGone(t, groups)
			if err == nil || len(groups) != watchWaits {
				t.Fatalf("unexpected helper result: %v\n%s", err, out)
			}
			if mode == "fatal" {
				if !strings.Contains(string(out), "intentional failure with full wait slots") || !strings.Contains(string(out), "cleanup complete") {
					t.Fatalf("failed before cleanup: %s", out)
				}
			} else if cmd.ProcessState.Sys().(syscall.WaitStatus).Signal() != syscall.SIGKILL || ctx.Err() != nil {
				t.Fatalf("unexpected helper result: %v\n%s", err, out)
			}
		})
	}
}
