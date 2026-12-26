package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/apppb"
	"github.com/openvandra/vandra/internal/node"
)

// TestMain has the test binary be the program itself, as a release under
// trial and the plugins that starts.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == pluginCommand && os.Getenv("VANDRA_TEST_EXIT_PLUGIN") != "" {
		var first [1]byte
		_, _ = os.Stdin.Read(first[:])
		switch os.Getenv("VANDRA_TEST_EXIT_PLUGIN") {
		case "fault":
			_ = os.Args[len(os.Args)]
		case "no memory":
			panic("OOM")
		}
		_, _ = os.Stderr.WriteString("fatal error: thread exhaustion\n")
		os.Exit(23)
	}
	if len(os.Args) > 1 && os.Args[1] == pluginCommand && os.Getenv("VANDRA_TEST_SLOW_PLUGIN") == "1" {
		time.Sleep(time.Minute)
	}
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case node.TrialCommand, pluginCommand, "admission-plugin":
			main()
			os.Exit(0)
		}
	}
	os.Exit(m.Run())
}

func TestTrialPluginExitDuringInitialize(t *testing.T) {
	defer slog.SetDefault(slog.Default())
	for _, test := range []struct {
		how, status string
		reason      apppb.UpdateFailureReason
	}{
		{"exit", "exit status 23", apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_SYSTEM},
		{"no memory", "exit status 2", apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_SYSTEM},
		{"fault", "exit status 2", apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_CRASHED},
	} {
		t.Run(test.how, func(t *testing.T) {
			t.Setenv("VANDRA_TEST_EXIT_PLUGIN", test.how)
			var report node.TrialReport
			tryRelease(t.Context(), t.TempDir(), []string{"--agents", "fake"}, &report)
			if report.Stage != "agent" || report.Reason != test.reason || !strings.Contains(report.Error, test.status) {
				t.Fatalf("plugin exit: %+v", report)
			}
		})
	}
}

func TestTrialPluginDeadline(t *testing.T) {
	t.Setenv("VANDRA_TEST_SLOW_PLUGIN", "1")
	previous := slog.Default()
	defer slog.SetDefault(previous)
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	var report node.TrialReport
	tryRelease(ctx, t.TempDir(), []string{"--agents", "fake"}, &report)
	if report.Stage != "agent" || report.Reason != apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_TIMED_OUT {
		t.Fatalf("plugin deadline: %+v", report)
	}
}

func tryHere(t *testing.T, dir string, args ...string) node.TrialReport {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), os.Args[0], append([]string{node.TrialCommand, "--protocol", "1", "--dir", dir, "--"}, args...)...)
	cmd.Env = append(os.Environ(), "HOME="+filepath.Join(dir, "home"), "XDG_CONFIG_HOME="+filepath.Join(dir, "home"))
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = stdin.Close() }()
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("trial: %v, %s", err, out)
	}
	var report node.TrialReport
	if err := json.Unmarshal(out, &report); err != nil {
		t.Fatalf("report %q: %v", out, err)
	}
	return report
}

// A trial starts a whole Node, yet touches nothing its options name: the
// running Node still has its directory, log, ports and relays.
func TestTrialStartsApartFromTheRunningNode(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "vt")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	// The running Node's port, which its options also name as a relay.
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = taken.Close() }()
	dialled := make(chan struct{}, 1)
	go func() {
		if c, err := taken.Accept(); err == nil {
			_ = c.Close()
			dialled <- struct{}{}
		}
	}()
	own := filepath.Join(dir, "own")
	addr := taken.Addr().String()
	report := tryHere(t, filepath.Join(dir, "trial"),
		"--dir", own, "--scratch", filepath.Join(own, "scratch"), "--log", filepath.Join(own, "node.log"),
		"--listen", addr, "--https-listen", addr, "--tls-cert", filepath.Join(own, "cert.pem"), "--tls-key", filepath.Join(own, "key.pem"),
		"--relay", "ws://"+addr+"/", "--lan", "--exit", "--agents", "auto",
		"--plugin", "mine="+filepath.Join(own, "plugin"), "--acp", "other="+filepath.Join(own, "acp"),
		"--admission-plugin", "door="+filepath.Join(own, "door"), "--stdin-tether")
	if report.Reason != 0 || report.Version != buildVersion() {
		t.Fatalf("trial failed: %+v", report)
	}
	if _, err := os.Stat(own); !os.IsNotExist(err) {
		t.Fatalf("the trial touched the running Node's directory: %v", err)
	}
	select {
	case <-dialled:
		t.Fatal("the trial dialled the running Node's relay")
	case <-time.After(100 * time.Millisecond):
	}
}

func TestTrialRefusesOptionsItDoesNotKnow(t *testing.T) {
	for _, args := range [][]string{{"--of-another-release"}, {"--agents", "nobody"}, {"--relay", "not a url"}} {
		if report := tryHere(t, t.TempDir(), args...); report.Reason != apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_OPTIONS {
			t.Errorf("%v: %+v", args, report)
		}
	}
}

func TestTrialDeclinesAnUpdaterTooOld(t *testing.T) {
	var out bytes.Buffer
	// Never closed: its end would be the trial's.
	in, _ := io.Pipe()
	if err := runUpdateTrial([]string{"--protocol", "0", "--dir", t.TempDir(), "--"}, in, &out); err != nil {
		t.Fatal(err)
	}
	var report node.TrialReport
	if err := json.Unmarshal(out.Bytes(), &report); err != nil || !report.Declined || report.Reason != apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_NEEDS_UPDATER {
		t.Fatalf("%+v, %v", report, err)
	}
}
