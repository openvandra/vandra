package pi

import (
	"context"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
)

// StopResting ends every pi held for a session, none running a turn: those
// an earlier Node left and any this one left behind.
func (a *Agent) StopResting(ctx context.Context) error {
	dir, err := a.holds()
	if err != nil {
		return err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	var errs []error
	for _, e := range entries {
		// A session's socket is named by its id's hash.
		if b, err := hex.DecodeString(e.Name()); err != nil || len(b) != 8 {
			continue
		}
		errs = append(errs, endLeftover(ctx, filepath.Join(dir, e.Name())))
	}
	return errors.Join(errs...)
}
