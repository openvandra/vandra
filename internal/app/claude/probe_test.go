package claude

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/apppb"
)

func TestModelsAndCommandsShareProbe(t *testing.T) {
	for _, commandsFirst := range []bool{false, true} {
		t.Run(map[bool]string{false: "models first", true: "commands first"}[commandsFirst], func(t *testing.T) {
			h := newHarness(t)
			var models []*apppb.Model
			var commands []*apppb.Command
			var err error
			if commandsFirst {
				commands, err = h.agent.Commands(ctx(t))
				if err != nil {
					t.Fatal(err)
				}
				models, err = h.agent.Models(ctx(t))
			} else {
				models, err = h.agent.Models(ctx(t))
				if err != nil {
					t.Fatal(err)
				}
				commands, err = h.agent.Commands(ctx(t))
			}
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(commands, initCommands()) {
				t.Fatalf("commands %v", commands)
			}
			if len(models) != 4 || models[0].GetId() != "" || models[0].GetStandsFor() != "Swift" || models[0].GetDefaultEffort() != "medium" ||
				models[1].GetId() != "swift" || models[1].GetDefaultEffort() != "low" {
				t.Fatalf("models %v", models)
			}
			if log := h.logLines(); len(log) != 1 || !strings.Contains(log[0], "--no-session-persistence") {
				t.Fatalf("launches %q", log)
			}
		})
	}
}

func TestConcurrentModelsAndCommandsShareProbe(t *testing.T) {
	h := newHarness(t)
	c := ctx(t)
	errs := make(chan error, 8)
	for range 4 {
		go func() { _, err := h.agent.Models(c); errs <- err }()
		go func() { _, err := h.agent.Commands(c); errs <- err }()
	}
	for range 8 {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	if log := h.logLines(); len(log) != 1 {
		t.Fatalf("launches %q", log)
	}
}

func TestProbeExpires(t *testing.T) {
	h := newHarness(t)
	if _, err := h.agent.Commands(ctx(t)); err != nil {
		t.Fatal(err)
	}
	h.agent.probeMu.Lock()
	h.agent.probed.until = time.Now().Add(-time.Second)
	h.agent.probeMu.Unlock()
	if _, err := h.agent.Models(ctx(t)); err != nil {
		t.Fatal(err)
	}
	if log := h.logLines(); len(log) != 2 {
		t.Fatalf("launches %q", log)
	}
}

func TestExitProbeOverridesTelemetry(t *testing.T) {
	h := newHarness(t)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	h.agent.Engine = filepath.Join(t.TempDir(), "engine")
	stale := filepath.Join(h.agent.Engine, "vandra-claude-models-old")
	if err := os.MkdirAll(stale, 0o700); err != nil {
		t.Fatal(err)
	}
	root, err := filepath.EvalSymlinks(h.agent.Engine)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("SYNTHETIC_PROBE_ROOT", root)
	for _, entry := range exitQuiet {
		k, _, _ := strings.Cut(entry, "=")
		t.Setenv(k, "conflict")
	}
	h.agent.EngineOnly = true
	if _, err := h.agent.Models(ctx(t)); err != nil {
		t.Fatal(err)
	}
	if entries, err := os.ReadDir(root); err != nil || len(entries) != 0 {
		t.Fatalf("probe scratch retained: %v, %v", entries, err)
	}
}
