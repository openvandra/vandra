//go:build !windows

package agyplan

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/apppb"
)

func TestClosingEndsAgyMidRead(t *testing.T) {
	path, runs := fakeAgy(t, usageJSON, 0, "30")
	r := &Reader{Path: path, Version: "1.5.25", Dir: t.TempDir()}
	read := make(chan []*apppb.LimitWindow)
	go func() {
		got, _ := r.PlanLimits(t.Context(), false)
		read <- got
	}()
	pids := filepath.Join(filepath.Dir(path), "runs")
	for runs() == 0 {
		time.Sleep(10 * time.Millisecond)
	}
	b, _ := os.ReadFile(pids)
	pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	start := time.Now()
	r.Close()
	if got := <-read; got != nil || time.Since(start) > 5*time.Second {
		t.Fatalf("read %v, closed after %v", got, time.Since(start))
	}
	if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
		t.Fatalf("agy %d outlived its plugin: %v", pid, err)
	}
	if got, _ := r.PlanLimits(t.Context(), false); got != nil || runs() != 1 {
		t.Fatal("a closed reader ran agy")
	}
}
