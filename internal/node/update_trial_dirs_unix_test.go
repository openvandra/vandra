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

	"github.com/openvandra/vandra/internal/apppb"
	"github.com/openvandra/vandra/internal/node/selfupdate"
)

func TestTrialRetryAfterLeaseRelease(t *testing.T) {
	for _, other := range [][]string{{"/bin/sleep", "60"}, {"/bin/cat"}} {
		t.Run(filepath.Base(other[0]), func(t *testing.T) { retryAfterLeaseRelease(t, other) })
	}
}

// retryAfterLeaseRelease has the command argv lead a group whose ID was
// the trial's.
func retryAfterLeaseRelease(t *testing.T, argv []string) {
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
	other := exec.CommandContext(t.Context(), argv[0], argv[1:]...)
	other.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	// Kept open, so that one reading it stays.
	if _, err := other.StdinPipe(); err != nil {
		t.Fatal(err)
	}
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

func TestTrialGroupReuse(t *testing.T) {
	for err, left := range map[error]bool{syscall.ESRCH: true, syscall.EPERM: true, syscall.EINVAL: false} {
		if groupLeft(err) != left {
			t.Errorf("%v: left %v", err, !left)
		}
	}
	for ps, unrelated := range map[string]bool{
		"Ss   /usr/sbin/cron\n":                      true,
		"S    /bin/sleep 60\n":                       true,
		"S    /tmp/vandra update-trial --dir /tmp\n": false,
		"Z    [cron] <defunct>\n":                    false,
		"Z    (cron)\n":                              false,
		"S    [cron]\n":                              false,
		"S\n":                                        false,
		"":                                           false,
	} {
		if unrelatedLeader(ps) != unrelated {
			t.Errorf("%q: unrelated %v", ps, !unrelated)
		}
	}
}

// A bad memory access counts against the release only where the Go runtime
// reported it.
func TestTrialKilledBySignal(t *testing.T) {
	for _, test := range []struct {
		name, script string
		reason       apppb.UpdateFailureReason
	}{
		{"segv", "kill -SEGV $$", apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_SYSTEM},
		{"bus", "kill -BUS $$", apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_SYSTEM},
		{"reported segv", "echo 'SIGSEGV: segmentation violation' >&2; kill -SEGV $$", apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_CRASHED},
		{"ill", "kill -ILL $$", apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_CRASHED},
	} {
		t.Run(test.name, func(t *testing.T) {
			base := shortDir(t)
			exe := filepath.Join(base, "release")
			if err := os.WriteFile(exe, []byte("#!/bin/sh\nulimit -c 0\n"+test.script+"\n"), 0o700); err != nil {
				t.Fatal(err)
			}
			err := newTrials(base, nil, slog.New(slog.DiscardHandler)).try(t.Context(), exe, selfupdate.Release{Version: "2.0.0", Built: 200})
			if failure, ok := errors.AsType[*trialError](err); !ok || failure.reason != test.reason {
				t.Fatalf("%v", err)
			}
		})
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
