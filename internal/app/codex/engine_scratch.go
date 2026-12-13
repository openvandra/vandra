package codex

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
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
	if err := os.MkdirAll(a.EngineState, 0o700); err != nil {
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
