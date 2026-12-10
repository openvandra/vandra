package app

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/Bowl42/keywire/go/state"
)

const (
	// secretRequests is the folder of Secrets holding the values sessions
	// asked their users for, a folder per session.
	secretRequests = "requests"
	// secretKeep is how long such a value is kept, at most: its session's
	// commands read it soon after it is given, and the longer it stays the
	// longer it may leak.
	secretKeep = 24 * time.Hour
	// secretSweepEvery is how often values past secretKeep are removed.
	secretSweepEvery = time.Hour
	// maxSessionSecrets bounds the values kept for one session.
	maxSessionSecrets = 32
)

// secretDir is the folder of session's values.
func (a *App) secretDir(session string) string {
	return filepath.Join(a.Secrets, secretRequests, session)
}

// secretPath is where the value of field, given for request of session, is
// kept.
func (a *App) secretPath(session, request, field string) string {
	return filepath.Join(a.secretDir(session), request+"."+field)
}

// writeSecrets writes values, by field, for request of session, each in a
// file of its own only this user may read, and says where. Written again,
// as when an update is tried again, a value replaces itself.
func (a *App) writeSecrets(session, request string, fields []string, values map[string]string) (map[string]string, error) {
	if a.Secrets == "" || !validID(session) {
		return nil, errors.New("app: this Node keeps no secrets")
	}
	dir := a.secretDir(session)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	kept, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	paths := make(map[string]string, len(fields))
	fresh := 0
	for _, f := range fields {
		paths[f] = a.secretPath(session, request, f)
		if _, err := os.Lstat(paths[f]); err != nil {
			fresh++
		}
	}
	if len(kept)+fresh > maxSessionSecrets {
		return nil, &state.Rejection{Code: "full", Message: "too many secrets are kept for this session"}
	}
	for _, f := range fields {
		if err := writeFile(dir, paths[f], []byte(values[f])); err != nil {
			removeAll(paths)
			return nil, err
		}
	}
	return paths, nil
}

func removeAll(paths map[string]string) {
	for _, p := range paths {
		_ = os.Remove(p)
	}
}

// forgetSecrets removes every value session was given.
func (a *App) forgetSecrets(session string) {
	if a.Secrets == "" || !validID(session) {
		return
	}
	_ = os.RemoveAll(a.secretDir(session))
}

// sweepSecrets removes, at now, the values kept past secretKeep, the
// parts of any write a failure left, and the folders left empty.
func (a *App) sweepSecrets(now time.Time) error {
	root := filepath.Join(a.Secrets, secretRequests)
	sessions, err := os.ReadDir(root)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, s := range sessions {
		dir := filepath.Join(root, s.Name())
		if !s.IsDir() {
			_ = os.Remove(dir)
			continue
		}
		files, err := os.ReadDir(dir)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		left := len(files)
		for _, f := range files {
			info, err := f.Info()
			if err == nil && now.Sub(info.ModTime()) < secretKeep {
				continue
			}
			if err := os.RemoveAll(filepath.Join(dir, f.Name())); err == nil || errors.Is(err, os.ErrNotExist) {
				left--
			}
		}
		if left == 0 {
			_ = os.Remove(dir)
		}
	}
	return nil
}

// secretsLoop removes the values kept past secretKeep as the Node starts
// and every secretSweepEvery after, until ctx ends.
func (a *App) secretsLoop(ctx context.Context) {
	if a.Secrets == "" {
		return
	}
	t := time.NewTicker(secretSweepEvery)
	defer t.Stop()
	for {
		if err := a.sweepSecrets(time.Now()); err != nil {
			slog.Info("removing old secrets failed", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
