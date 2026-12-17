//go:build !windows

package codex

import (
	"os"
	"path/filepath"
	"testing"
)

func TestExitScratchRejectsReplacement(t *testing.T) {
	a := &Agent{EngineState: filepath.Join(t.TempDir(), "engine")}
	if err := os.Mkdir(a.EngineState, 0700); err != nil {
		t.Fatal(err)
	}
	if err := a.PinExitStorage(); err != nil {
		t.Fatal(err)
	}
	if _, err := a.engineScratch(enginePrefix); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(a.EngineState, a.EngineState+".old"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.engineScratch(enginePrefix); err == nil {
		t.Fatal("recreated missing engine root")
	}
	if err := os.Mkdir(a.EngineState, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := a.engineScratch(bridgePrefix); err == nil {
		t.Fatal("used replacement root")
	}
}
