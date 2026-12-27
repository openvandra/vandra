package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/openvandra/vandra/internal/node"
)

func TestHealthCommandReportsServiceAndAppRunners(t *testing.T) {
	for _, tc := range []struct {
		name     string
		info     node.HealthInfo
		wantText []string
	}{
		{
			name: "background service",
			info: node.HealthInfo{
				Status: "ok", Runner: node.RunnerService, Service: "launchd",
				PID: 2048, Version: "0.9.0", Dir: "/fake/dir", Listen: "127.0.0.1:7878",
			},
			wantText: []string{"status: running", "runner: service (launchd)", "pid: 2048", "version: 0.9.0", "dir: /fake/dir"},
		},
		{
			name: "bundled app",
			info: node.HealthInfo{
				Status: "ok", Runner: node.RunnerApp,
				PID: 3096, Version: "0.9.0", Dir: "/fake/dir", Listen: "127.0.0.1:7878",
			},
			wantText: []string{"status: running", "runner: app", "pid: 3096", "dir: /fake/dir"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			probe := func(string) (node.HealthInfo, error) { return tc.info, nil }
			var text bytes.Buffer
			if err := checkHealth(&text, []string{"--dir", "/fake/dir"}, probe); err != nil {
				t.Fatal(err)
			}
			for _, want := range tc.wantText {
				if !strings.Contains(text.String(), want) {
					t.Fatalf("text missing %q:\n%s", want, text.String())
				}
			}
			var raw bytes.Buffer
			if err := checkHealth(&raw, []string{"--dir", "/fake/dir", "--json"}, probe); err != nil {
				t.Fatal(err)
			}
			var report healthReport
			if err := json.Unmarshal(raw.Bytes(), &report); err != nil {
				t.Fatalf("json: %v: %s", err, raw.String())
			}
			if !report.Running || report.Runner != tc.info.Runner || report.Service != tc.info.Service || report.PID != tc.info.PID {
				t.Fatalf("report = %+v", report)
			}
		})
	}
}

func TestHealthCommandHandlesLegacyAndStoppedNodes(t *testing.T) {
	var out bytes.Buffer
	err := checkHealth(&out, []string{"--dir", "/fake/dir"}, func(string) (node.HealthInfo, error) {
		return node.HealthInfo{Status: "ok", Runner: "unknown", Dir: "/fake/dir"}, node.ErrHealthUnsupported
	})
	if err != nil {
		t.Fatalf("legacy Node health returned error: %v", err)
	}
	if !strings.Contains(out.String(), "older Node without health check support") {
		t.Fatalf("unexpected legacy output: %s", out.String())
	}

	out.Reset()
	err = checkHealth(&out, []string{"--dir", "/fake/dir", "--json"}, func(string) (node.HealthInfo, error) {
		return node.HealthInfo{}, errors.New("no Node is running")
	})
	var exitErr *exitError
	if !errors.As(err, &exitErr) || exitErr.status != 1 {
		t.Fatalf("stopped Node error = %v, want exit 1", err)
	}
	var report healthReport
	if uErr := json.Unmarshal(out.Bytes(), &report); uErr != nil {
		t.Fatalf("stopped JSON: %v: %s", uErr, out.String())
	}
	if report.Running || report.Status != "not running" {
		t.Fatalf("unexpected stopped report: %+v", report)
	}
}

func TestNodeRunnerClassification(t *testing.T) {
	for _, tc := range []struct {
		tethered    bool
		marker      string
		wantRunner  string
		wantService string
	}{
		{false, "launchd", node.RunnerService, "launchd"},
		{false, "systemd", node.RunnerService, "systemd"},
		{false, "schtasks", node.RunnerService, "schtasks"},
		{true, "", node.RunnerApp, ""},
		{false, "", node.RunnerManual, ""},
	} {
		r, s := nodeRunner(tc.tethered, tc.marker)
		if r != tc.wantRunner || s != tc.wantService {
			t.Errorf("nodeRunner(%v, %q) = (%q, %q), want (%q, %q)", tc.tethered, tc.marker, r, s, tc.wantRunner, tc.wantService)
		}
	}
}
