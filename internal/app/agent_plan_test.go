//go:build !windows

package app

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/openvandra/vandra/internal/app/internal/agentcatalog"
	"github.com/openvandra/vandra/internal/app/internal/agentops"
	"github.com/openvandra/vandra/internal/apppb"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestCatalogPlannerRejectsOlderBunForOmp(t *testing.T) {
	home := t.TempDir()
	bin := filepath.Join(home, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	writeBun := func(ver string) {
		body := "#!/bin/sh\necho " + ver + "\n"
		if err := os.WriteFile(filepath.Join(bin, "bun"), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin)
	t.Setenv("BUN_INSTALL", "")

	recipe, ok := agentcatalog.Lookup("linux", "omp")
	if !ok {
		t.Fatal("omp recipe missing")
	}
	bunMethod, ok := methodFor(recipe, apppb.InstallMethod_INSTALL_METHOD_BUN)
	if !ok {
		t.Fatal("omp bun method missing")
	}
	fetcher := &agentcatalog.Fetcher{
		GOOS:   "linux",
		GOARCH: "amd64",
		Client: &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(`{"latest":"19.4.1"}`)),
				Header:     make(http.Header),
			}, nil
		})},
	}
	plan := catalogPlanner("linux", fetcher, home)
	op := &apppb.AgentOperation{Agent: "omp", Action: apppb.AgentAction_AGENT_ACTION_INSTALL, Method: apppb.InstallMethod_INSTALL_METHOD_BUN}

	// Older bun is rejected before installing.
	writeBun("1.3.14")
	_, err := plan(context.Background(), op, recipe, bunMethod, nil, t.TempDir())
	var fail *agentops.Failure
	if !errors.As(err, &fail) || fail.Code != "prerequisite" || !strings.Contains(fail.Message, "1.4.4") || !strings.Contains(fail.Message, "1.3.14") {
		t.Fatalf("older bun: err = %v", err)
	}

	// Bun meeting the minimum is accepted.
	writeBun("1.4.4")
	got, err := plan(context.Background(), op, recipe, bunMethod, nil, t.TempDir())
	if err != nil {
		t.Fatalf("bun 1.4.4 rejected: %v", err)
	}
	if got.Version != "19.4.1" {
		t.Fatalf("planned version = %q", got.Version)
	}
}

// A native program is updated by asking that installation itself, not
// another on the search path, and with no installer downloaded.
func TestCatalogPlannerUpdatesANativeProgramWithItself(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	t.Setenv("PATH", t.TempDir())
	fetcher := &agentcatalog.Fetcher{GOOS: "linux", GOARCH: "amd64", Client: &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return nil, errors.New("offline")
	})}}
	plan := catalogPlanner("linux", fetcher, home)
	for _, id := range []string{"claude", "codex", "agy", "agy-acp"} {
		recipe, _ := agentcatalog.Lookup("linux", id)
		method, ok := methodFor(recipe, apppb.InstallMethod_INSTALL_METHOD_NATIVE)
		if !ok {
			t.Fatalf("%s has no native method", id)
		}
		program := filepath.Join(home, "synthetic", id)
		inst := &apppb.AgentInstallation{Id: "i", Path: program, Method: apppb.InstallMethod_INSTALL_METHOD_NATIVE, Prefix: filepath.Dir(program)}
		op := &apppb.AgentOperation{Agent: id, Action: apppb.AgentAction_AGENT_ACTION_UPDATE, Method: apppb.InstallMethod_INSTALL_METHOD_NATIVE}
		got, err := plan(context.Background(), op, recipe, method, inst, t.TempDir())
		if err != nil {
			t.Fatalf("%s: %v", id, err)
		}
		if strings.Join(got.Spec.Argv, " ") != program+" update" || got.Cleanup != nil {
			t.Fatalf("%s: argv %q, installer downloaded %v", id, got.Spec.Argv, got.Cleanup != nil)
		}
	}
}
