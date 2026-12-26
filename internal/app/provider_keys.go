package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/openvandra/keywire/go/state"
)

// keyWritten runs, in tests, once a save has written a new key, before
// the row naming it is.
var keyWritten = func() error { return nil }

func newKeyVersion() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// writeKey writes provider id's key, as version, in a file of its own,
// made for it alone: until a row names it, it is swept like any other
// file none names, written in part or whole.
func (a *App) writeKey(id, version, secret string) error {
	if err := os.MkdirAll(a.Secrets, 0o700); err != nil {
		return err
	}
	path := filepath.Join(a.Secrets, id+"."+version)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = f.WriteString(secret)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(path)
	}
	return err
}

// keyFiles lists the key files kept, each with the provider it is of.
func (a *App) keyFiles() (map[string]string, error) {
	entries, err := os.ReadDir(a.Secrets)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	files := map[string]string{}
	for _, e := range entries {
		id, _, _ := strings.Cut(e.Name(), ".")
		if !e.IsDir() && validID(id) {
			files[e.Name()] = id
		}
	}
	return files, nil
}

// providerCount counts the providers whose keys are kept.
func (a *App) providerCount() int {
	files, _ := a.keyFiles()
	ids := map[string]struct{}{}
	for _, id := range files {
		ids[id] = struct{}{}
	}
	return len(ids)
}

// dropKeys removes every key file of provider id, as it is removed.
func (a *App) dropKeys(id string) error {
	files, err := a.keyFiles()
	if err != nil {
		return err
	}
	for name, of := range files {
		if of != id {
			continue
		}
		if err := os.Remove(filepath.Join(a.Secrets, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

// dropUnnamedKeys removes the key files no provider names: those a save
// replaced, or wrote and did not commit.
func (a *App) dropUnnamedKeys(ctx context.Context) error {
	if a.Secrets == "" {
		return nil
	}
	// Within an update, which no save comes between.
	return a.srv.Update(ctx, func(tx state.Tx) error {
		files, err := a.keyFiles()
		if err != nil {
			return err
		}
		for name, id := range files {
			p, err := loadProvider(tx, id)
			switch {
			case err == nil && filepath.Base(a.keyFile(p)) == name:
				continue
			case err != nil && !isNotFound(err):
				return err
			}
			if err := os.Remove(filepath.Join(a.Secrets, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
		return nil
	})
}

// keysLoop removes the key files no provider names, as the Node starts
// and after each new key, until ctx ends.
func (a *App) keysLoop(ctx context.Context) {
	for {
		if err := a.dropUnnamedKeys(ctx); err != nil && ctx.Err() == nil {
			slog.Info("removing replaced provider keys failed", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-a.keysChanged:
		}
	}
}
