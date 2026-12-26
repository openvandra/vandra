package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
	"github.com/openvandra/vandra/internal/node"
)

type failedInspection struct{ app.Updates }

func (failedInspection) ApplyUpdate(_ context.Context, target *apppb.PlannedUpdate) (app.UpdateInfo, error) {
	if !target.RetryRefused {
		return app.UpdateInfo{}, app.ErrUpdateRefused
	}
	return app.UpdateInfo{State: app.UpdateDownloading}, nil
}

func (failedInspection) InspectUpdate(context.Context, bool) (app.UpdateInfo, string, *apppb.PlannedUpdate, error) {
	info := app.UpdateInfo{Version: "1", Built: 1, Restarts: true, State: app.UpdateError, Error: "trial failed", AvailableRefused: true}
	return info, "linux-amd64", &apppb.PlannedUpdate{Version: "2", Built: 2, Sha256: strings.Repeat("a", 64)}, nil
}

func TestUpdateCLI(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "vu")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	ln, err := net.Listen("unix", filepath.Join(dir, "control.sock"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	nodes := []node.UpdateNode{{Name: "Home", Key: "aaaa11", Local: true}, {Name: "Away", Key: "aaaa22"}}
	var mu sync.Mutex
	var checks, installs, forced []string
	busy := nodes[0].Key
	localCurrent := false
	wrongBuild := false
	updated := map[string]bool{}
	serve := func(c net.Conn) {
		defer func() { _ = c.Close() }()
		line, _ := bufio.NewReader(c).ReadString('\n')
		if line == "update nodes\n" {
			_ = json.NewEncoder(c).Encode(nodes)
			return
		}
		var q node.UpdateRequest
		if json.Unmarshal([]byte(strings.TrimPrefix(line, "update ")), &q) != nil {
			_, _ = fmt.Fprintln(c, "error: unexpected request")
			return
		}
		mu.Lock()
		defer mu.Unlock()
		status := &apppb.UpdateInspection{Current: &apppb.Update{Version: "1", Built: 1, Restarts: true}, Platform: "linux-amd64"}
		switch {
		case q.Check:
			checks = append(checks, q.Key)
			status.Target = &apppb.PlannedUpdate{Version: "2", Built: 2, Sha256: strings.Repeat("a", 64)}
			if localCurrent && q.Key == nodes[0].Key {
				status.Current.Version, status.Current.Built = "2", 2
				status.Target = nil
			}
			if q.Key == busy {
				status.Running = []string{"active"}
			}
		case q.Install != nil:
			installs = append(installs, q.Key)
			if q.Install.Force {
				forced = append(forced, q.Key)
			}
			status.Current.State = apppb.UpdateState_UPDATE_STATE_DOWNLOADING
			updated[q.Key] = true
		case q.Key == busy && !updated[q.Key]:
			status.Running = []string{"active"}
		case updated[q.Key]:
			status.Current.Version = "2"
			status.Current.Built = 2
			if wrongBuild {
				status.Current.Built = 3
			}
		}
		_ = json.NewEncoder(c).Encode(status)
	}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			serve(c)
		}
	}()
	run := func(args ...string) ([]updateResult, error) {
		t.Helper()
		var out bytes.Buffer
		err := runUpdate(append([]string{"--dir", dir, "--json"}, args...), &out)
		var rows []updateResult
		if e := json.Unmarshal(out.Bytes(), &rows); e != nil {
			t.Fatalf("results: %v, %s, %v", e, out.String(), err)
		}
		return rows, err
	}
	rows, err := run("--dry-run")
	if err != nil || len(rows) != 1 || !rows[0].Local || !slices.Equal(rows[0].Running, []string{"active"}) {
		t.Fatalf("dry run: %+v %v", rows, err)
	}
	if _, err := run(); err == nil {
		t.Fatal("busy Node accepted")
	}
	mu.Lock()
	if len(installs) != 0 || !slices.Equal(checks, []string{"aaaa11", "aaaa11"}) {
		t.Errorf("checks %v, installs %v", checks, installs)
	}
	mu.Unlock()
	// Both replies arrive after the deadline. Only the busy one times out.
	if rows, err := run("--wait", "1ns"); err == nil || len(rows) != 1 || !strings.Contains(rows[0].Error, "active") || strings.Contains(rows[0].Error, "--wait") {
		t.Fatalf("busy timeout: %+v %v", rows, err)
	}
	checkBusyPreview := func() {
		t.Helper()
		rows, err := run("--all", "--dry-run")
		if err != nil || len(rows) != 2 || !rows[1].Local || rows[1].Action != "busy" || rows[1].Error != "" {
			t.Fatalf("busy preview: %+v %v", rows, err)
		}
	}
	checkBusyPreview()
	if _, err := run("--all"); err == nil {
		t.Fatal("accepted a busy local Node in a batch")
	}
	mu.Lock()
	if len(installs) != 0 {
		t.Errorf("started installs despite a busy local Node: %v", installs)
	}
	mu.Unlock()
	if _, err := run("--all", "--update-anyway"); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	if !slices.Equal(forced, []string{"aaaa22", "aaaa11"}) {
		t.Fatalf("confirmation not forwarded: %v", forced)
	}
	clear(updated)
	installs = nil
	localCurrent = true
	mu.Unlock()
	checkBusyPreview()
	if _, err := run("--all"); err != nil {
		t.Fatalf("busy but current local Node blocked the remote update: %v", err)
	}
	mu.Lock()
	if !slices.Equal(installs, []string{nodes[1].Key}) {
		t.Errorf("expected only the remote install, got %v", installs)
	}
	localCurrent = false
	clear(updated)
	mu.Unlock()
	if _, err := run("--node", "Away", "--wait", "1ns"); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	busy = ""
	clear(updated)
	installs = nil
	mu.Unlock()
	if _, err := run("--all"); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	wrongBuild = true
	mu.Unlock()
	if _, err := run(); err == nil {
		t.Fatal("accepted the target version with a different build")
	}
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(installs, []string{"aaaa22", "aaaa11", "aaaa11"}) {
		t.Fatalf("install order: %v", installs)
	}
	if _, err := updateTargets(nodes, []string{"aaaa"}, false); err == nil {
		t.Fatal("ambiguous key accepted")
	}
}

// A refused Node stops no other's update, and a Node whose release failed
// its trial start is told to need no repair.
func TestUpdateCLITellsTrialFailures(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "vu")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	ln, err := net.Listen("unix", filepath.Join(dir, "control.sock"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	nodes := []node.UpdateNode{{Name: "Home", Key: "aaaa11", Local: true}, {Name: "Away", Key: "aaaa22"}}
	failure := &apppb.UpdateFailure{
		Version: "2", Built: 2, Stage: apppb.UpdateStage_UPDATE_STAGE_TRIAL,
		Reason: apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_CRASHED, Detail: "it crashed while starting", FailedMs: 1, Refused: true,
	}
	owner := &app.App{Updates: failedInspection{}}
	var legacy, forwarded atomic.Bool
	go func() {
		asked := false
		retried := false
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			line, _ := bufio.NewReader(c).ReadString('\n')
			var q node.UpdateRequest
			if line == "update nodes\n" {
				_ = json.NewEncoder(c).Encode(nodes)
			} else if json.Unmarshal([]byte(strings.TrimPrefix(line, "update ")), &q) == nil {
				u := &apppb.Update{Version: "1", Built: 1, Restarts: true}
				status := &apppb.UpdateInspection{Current: u, Platform: "linux-amd64"}
				if q.Check {
					status.Target = &apppb.PlannedUpdate{Version: "2", Built: 2, Sha256: strings.Repeat("a", 64)}
				}
				switch {
				case q.Key == nodes[1].Key && q.Check:
					status, err = owner.OwnerUpdate(t.Context(), keywire.NodeID{}, true, nil)
					if err != nil {
						t.Error(err)
						_ = c.Close()
						return
					}
					status.Current.LastFailure = failure
					if legacy.Load() {
						status.Current.LastFailure = nil
						status.Current.AvailableRefused = false
					}
				case q.Key == nodes[1].Key && q.Install != nil:
					if legacy.Load() {
						// The old local control protocol only forwards these fields.
						plan := &apppb.PlannedUpdate{Version: q.Install.Version, Built: q.Install.Built, Sha256: q.Install.Sha256, Force: q.Install.Force}
						forwarded.Store(q.Install.RetryRefused)
						if _, err := owner.OwnerUpdate(t.Context(), keywire.NodeID{}, false, plan); err != nil {
							_, _ = fmt.Fprintln(c, "error: "+err.Error())
							_ = c.Close()
							continue
						}
					}
					retried = q.Install.RetryRefused
					u.State = apppb.UpdateState_UPDATE_STATE_DOWNLOADING
				case q.Key == nodes[1].Key && retried:
					u.Version, u.Built = "2", 2
				case q.Install != nil:
					asked = true
					u.State = apppb.UpdateState_UPDATE_STATE_DOWNLOADING
				case asked:
					u.State, u.Error, u.LastFailure = apppb.UpdateState_UPDATE_STATE_ERROR, "failed", failure
				}
				_ = json.NewEncoder(c).Encode(status)
			}
			_ = c.Close()
		}
	}()
	var out bytes.Buffer
	if err := runUpdate([]string{"--dir", dir, "--json", "--all"}, &out); err == nil {
		t.Fatal("a failed update succeeded")
	}
	var rows []updateResult
	if err := json.Unmarshal(out.Bytes(), &rows); err != nil || len(rows) != 2 {
		t.Fatalf("results: %v, %s", err, out.String())
	}
	if rows[0].Action != "refused" || rows[1].Action != "failed" {
		t.Fatalf("actions: %q, %q", rows[0].Action, rows[1].Action)
	}
	out.Reset()
	if err := runUpdate([]string{"--dir", dir, "--node", "Away", "--retry-refused"}, &out); err != nil {
		t.Fatalf("immediate retry: %v, %s", err, out.String())
	}
	legacy.Store(true)
	out.Reset()
	if err := runUpdate([]string{"--dir", dir, "--node", "Away", "--retry-refused"}, &out); err == nil || !forwarded.Load() || !strings.Contains(out.String(), app.ErrUpdateRefused.Error()) {
		t.Fatalf("old local relay: %v, %s", err, out.String())
	}
	for _, r := range rows {
		if r.Failure == nil || r.Failure.Reason != "crashed" || !strings.Contains(r.Error, "Still running 1") ||
			!strings.Contains(r.Error, "--retry-refused") || strings.Contains(r.Error, "restore") {
			t.Errorf("%s: %q, %+v", r.Name, r.Error, r.Failure)
		}
	}
}
