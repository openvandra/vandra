package codex

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/openvandra/vandra/internal/bridge"
)

const (
	enginePrefix = "vandra-codex-engine-"
	bridgePrefix = "vandra-bridge-"
)

// Warm-up and runs may start together. Neither may create scratch until
// the other has finished removing leftovers from the previous process.
func (a *Agent) engineScratch(prefix string) (string, error) {
	if a.EngineState == "" {
		return "", errors.New("codex: no engine state directory")
	}
	if len(a.engineRootID) > 0 {
		if !bytes.Equal(a.engineRootID, bridge.RootID(a.EngineState)) {
			return "", errors.New("codex: Exit storage changed")
		}
	} else if err := os.MkdirAll(a.EngineState, 0o700); err != nil {
		return "", err
	}
	a.scratchOnce.Do(func() { a.scratchErr = sweepScratch(a.EngineState) })
	if a.scratchErr != nil {
		return "", a.scratchErr
	}
	return os.MkdirTemp(a.EngineState, prefix)
}

func sweepScratch(root string) error {
	entries, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if e.IsDir() && (strings.HasPrefix(e.Name(), enginePrefix) || strings.HasPrefix(e.Name(), bridgePrefix)) {
			if err := os.RemoveAll(filepath.Join(root, e.Name())); err != nil {
				return err
			}
		}
	}
	return nil
}

// PinExitStorage binds sqlite_home and scratch to this RAM generation. Never
// recreate the engine root on a backing filesystem if the mount disappears.
func (a *Agent) PinExitStorage() error {
	a.engineRootID = bridge.RootID(a.EngineState)
	if len(a.engineRootID) == 0 {
		return errors.New("codex: unavailable Exit storage")
	}
	return nil
}
