package node

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/apppb"
	"github.com/openvandra/vandra/internal/node/selfupdate"
)

// TestMain has the test binary be a release under trial, which does what
// its first option says and notes each start in the file its second names.
func TestMain(m *testing.M) {
	if len(os.Args) > 9 && os.Args[1] == TrialCommand {
		syntheticRelease(os.Args[7], os.Args[8], os.Args[9])
	}
	os.Exit(m.Run())
}

func syntheticRelease(mode, starts, addr string) {
	if mode == "child" {
		c, err := net.Dial("tcp", addr)
		if err != nil {
			panic(err)
		}
		time.Sleep(time.Minute)
		_ = c.Close()
		os.Exit(0)
	}
	before, _ := os.ReadFile(starts)
	if err := os.WriteFile(starts, append(before, '.'), 0o600); err != nil {
		panic(err)
	}
	report := TrialReport{Version: "2.0.0", Built: 200}
	switch mode {
	case "thread exhaustion", "failed to reserve page summary memory", "unrecognized fatal":
		_, _ = os.Stderr.WriteString("fatal error: " + mode + "\n")
		os.Exit(2)
	case "resource report":
		report.Reason = apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_START_FAILED
		_, _ = os.Stderr.WriteString("fatal error: thread exhaustion\n")
	case "blank lines", "trailing log":
		_ = json.NewEncoder(os.Stdout).Encode(report)
		if mode == "trailing log" {
			_, _ = os.Stdout.WriteString("late log")
		}
		_, _ = os.Stdout.WriteString("\r\n \t\n")
		os.Exit(0)
	case "oversized":
		report.Error = strings.Repeat("e", maxTrialReport+1)
	case "empty":
		os.Exit(0)
	case "threads":
		_, _ = os.Stderr.WriteString("runtime: failed to create new OS thread (errno=11)\nfatal error: newosproc\n")
		os.Exit(2)
	case "unknown":
		report.Reason = 99
	case "noise":
		_, _ = os.Stdout.WriteString(strings.Repeat("x", 2*maxTrialReport) + "\n")
	case "late":
		_ = json.NewEncoder(os.Stdout).Encode(report)
		time.Sleep(time.Minute)
	case "crash":
		_ = os.Args[len(os.Args)]
	case "crash once":
		if len(before) == 0 {
			_ = os.Args[len(os.Args)]
		}
	case "panic without memory":
		panic("OOM")
	case "panic without memory, by line":
		panic("libc_musl.go:249:mustMalloc:\nTODO OOM")
	case "panic with an error":
		panic(os.ErrPermission)
	case "alarming log":
		_, _ = os.Stderr.WriteString("fatal error: handled\npanic: runtime error: recovered\nout of memory\n")
	case "error":
		os.Exit(1)
	case "other build":
		report.Built = 199
	case "disk full":
		report.Reason = apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_NO_SPACE
	case "declines":
		report.Declined, report.Reason = true, 99
	case "hang":
		// What it starts minds neither its parent nor its input.
		args := slices.Clone(os.Args[1:])
		args[6] = "child"
		if err := exec.Command(os.Args[0], args...).Start(); err != nil {
			panic(err)
		}
		time.Sleep(time.Minute)
	case "alone":
		for _, v := range os.Environ() {
			if strings.HasPrefix(v, "CODEX_HOME=") || strings.HasPrefix(v, "VANDRA_") {
				os.Exit(1)
			}
		}
	}
	_ = json.NewEncoder(os.Stdout).Encode(report)
	os.Exit(0)
}

func TestTrialReleaseCommand(t *testing.T) {
	exe := os.Getenv("VANDRA_TRIAL_BINARY")
	if exe == "" {
		t.Skip("requires a release binary built for the trial")
	}
	trial := newTrials(shortDir(t), []string{"--agents", "fake", "--lan=false"}, slog.New(slog.DiscardHandler))
	if err := trial.try(t.Context(), exe, selfupdate.Release{Version: "2.0.0", Built: 200}); err != nil {
		t.Fatal(err)
	}
}

func TestTrialTellsABadBuildFromATroubledMachine(t *testing.T) {
	t.Setenv("CODEX_HOME", "synthetic")
	t.Setenv("VANDRA_TOKEN", "synthetic")
	for _, test := range []struct {
		mode   string
		reason apppb.UpdateFailureReason
		starts int
	}{
		{"alone", 0, 1},
		{"noise", 0, 1},
		{"threads", apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_SYSTEM, 1},
		{"unknown", apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_SYSTEM, 1},
		{"late", apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_TIMED_OUT, 1},
		{"crash once", 0, 2},
		{"crash", apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_CRASHED, 2},
		{"panic without memory", apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_SYSTEM, 1},
		{"panic without memory, by line", apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_SYSTEM, 1},
		{"panic with an error", apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_SYSTEM, 1},
		{"alarming log", 0, 1},
		// Status alone cannot tell a broken program from a machine failure.
		{"error", apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_SYSTEM, 1},
		{"empty", apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_SYSTEM, 1},
		{"thread exhaustion", apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_SYSTEM, 1},
		{"failed to reserve page summary memory", apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_SYSTEM, 1},
		{"unrecognized fatal", apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_SYSTEM, 1},
		{"resource report", apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_SYSTEM, 1},
		{"blank lines", 0, 1},
		{"trailing log", apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_SYSTEM, 1},
		{"oversized", apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_SYSTEM, 1},
		{"other build", apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_WRONG_BUILD, 2},
		{"disk full", apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_NO_SPACE, 1},
		{"declines", apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_DECLINED, 1},
		{"hang", apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_TIMED_OUT, 1},
	} {
		t.Run(test.mode, func(t *testing.T) {
			starts := t.TempDir() + "/starts"
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = ln.Close() }()
			trials := newTrials(shortDir(t), []string{test.mode, starts, ln.Addr().String()}, slog.New(slog.DiscardHandler))
			if test.mode == "hang" || test.mode == "late" {
				trials.limit = 3 * time.Second
			}
			err = trials.try(t.Context(), os.Args[0], selfupdate.Release{Version: "2.0.0", Built: 200})
			var reason apppb.UpdateFailureReason
			if failed, ok := errors.AsType[*trialError](err); ok {
				reason = failed.reason
			} else if err != nil {
				t.Fatal(err)
			}
			b, _ := os.ReadFile(starts)
			if reason != test.reason || len(b) != test.starts {
				t.Fatalf("%v after %d starts: %v", reason, len(b), err)
			}
			if _, err := os.Stat(trials.dir); !os.IsNotExist(err) {
				t.Fatalf("the trial's directory is left: %v", err)
			}
			if test.mode == "hang" {
				endsWithTheTrial(t, ln)
			}
		})
	}
}

func TestTrialShortDirectory(t *testing.T) {
	base := shortDir(t)
	dir := filepath.Join(base, strings.Repeat("界", (maxSocketPath-len(base)-15)/3))
	long := filepath.Join(base, strings.Repeat("界", 30))
	if err := os.MkdirAll(long, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", long)
	starts := filepath.Join(base, "starts")
	trial := newTrials(dir, []string{"alone", starts, ""}, slog.New(slog.DiscardHandler))
	release := selfupdate.Release{Version: "2.0.0", Built: 200}
	err := trial.try(t.Context(), os.Args[0], release)
	if failure, ok := errors.AsType[*trialError](err); !ok || failure.reason != apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_SYSTEM {
		t.Fatalf("long fallback: %v", err)
	}
	t.Setenv("TMPDIR", base)
	if err := trial.try(t.Context(), os.Args[0], release); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(starts); err != nil || string(data) != "." {
		t.Fatalf("starts: %q %v", data, err)
	}
}

// endsWithTheTrial fails unless the process that dialled ln has gone.
func endsWithTheTrial(t *testing.T, ln net.Listener) {
	t.Helper()
	_ = ln.(*net.TCPListener).SetDeadline(time.Now().Add(5 * time.Second))
	c, err := ln.Accept()
	if err != nil {
		t.Fatal("the trial started nothing:", err)
	}
	defer func() { _ = c.Close() }()
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	_, err = c.Read(make([]byte, 1))
	if e, ok := errors.AsType[net.Error](err); err == nil || ok && e.Timeout() {
		t.Fatal("what the trial started outlived it:", err)
	}
}
