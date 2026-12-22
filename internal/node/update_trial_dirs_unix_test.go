//go:build !windows

package node

import (
	"errors"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/Bowl42/vandra/internal/apppb"
	"github.com/Bowl42/vandra/internal/node/selfupdate"
)

func TestTrialRetryAfterLeaseRelease(t *testing.T) {
	base := shortDir(t)
	log := slog.New(slog.DiscardHandler)
	old := newTrials(base, nil, log)
	dir, err := old.prepare()
	if err != nil || dir != old.dir {
		t.Fatalf("fixed directory: %q %v", dir, err)
	}
	defer old.finish(dir)
	trial := newTrials(base, []string{"alone", filepath.Join(base, "starts"), ""}, log)
	release := selfupdate.Release{Version: "2.0.0", Built: 200}
	err = trial.try(t.Context(), os.Args[0], release)
	if failure, ok := errors.AsType[*trialError](err); !ok || failure.reason != apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_SYSTEM {
		t.Fatalf("occupied directory: %v", err)
	}
	// Simulate the recorded group ID being reused after the trial exits.
	other := exec.CommandContext(t.Context(), "/bin/sleep", "60")
	other.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := other.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = other.Process.Kill(); _ = other.Wait() }()
	if err := os.WriteFile(filepath.Join(dir, "group"), []byte(strconv.Itoa(other.Process.Pid)), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := old.lease.Close(); err != nil {
		t.Fatal(err)
	}
	old.lease = nil
	if err := trial.try(t.Context(), os.Args[0], release); err != nil {
		t.Fatal(err)
	}
}

func TestTrialRecovery(t *testing.T) {
	base := shortDir(t)
	t.Setenv("TMPDIR", base)
	dir := filepath.Join(base, strings.Repeat("d", 80))
	start := func() *trials { return newTrials(dir, nil, slog.New(slog.DiscardHandler)) }
	trial := start()
	path, err := trial.prepare()
	if err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(trial.recordPath()); err != nil || string(data) != path {
		t.Fatalf("missing recovery record: %q %v", data, err)
	}
	other, err := os.MkdirTemp(base, "vandra-trial-other-")
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, trial.prefix()+"link")
	if err := os.Symlink(other, link); err != nil {
		t.Fatal(err)
	}
	start()
	if _, err := os.Stat(path); err != nil {
		t.Fatal("active trial removed", err)
	}
	if err := trial.lease.Close(); err != nil {
		t.Fatal(err)
	}
	start()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("recorded directory remains", err)
	}
	orphan, err := os.MkdirTemp(base, trial.prefix())
	if err != nil {
		t.Fatal(err)
	}
	start()
	if _, err := os.Stat(orphan); !os.IsNotExist(err) {
		t.Fatal("unrecorded directory remains", err)
	}
	for _, kept := range []string{other, link} {
		if _, err := os.Lstat(kept); err != nil {
			t.Fatal(err)
		}
	}
}
