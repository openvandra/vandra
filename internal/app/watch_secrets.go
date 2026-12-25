package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/openvandra/keywire/go/state"
)

const watchRefPrefix = "vandra-secret:"

func secretRefs(session string) string { return "secret-refs/" + session }

func secretRefToken(session, request, field string) string {
	sum := sha256.Sum256([]byte(session + "\x00" + request + "\x00" + field))
	return watchRefPrefix + hex.EncodeToString(sum[:])
}

func putSecretRefs(tx state.Tx, session, request string, fields []string) error {
	for _, field := range fields {
		if err := tx.Put(secretRefs(session), secretRefToken(session, request, field), []byte(request+"."+field)); err != nil {
			return err
		}
	}
	return nil
}

type watchCredentials struct {
	Session   string
	Values    map[string]string
	Originals map[string]string // Reference to the original file name.
}

func (a *App) watchSecretDir() string { return filepath.Join(a.Secrets, "watches") }

func (a *App) keepWatchSecrets(tx state.Tx, w *sessionWatch, refs map[string]string) error {
	if a.Secrets == "" {
		return &state.Rejection{Code: "unavailable", Message: "this Node keeps no secrets"}
	}
	c := watchCredentials{Session: w.Session, Values: make(map[string]string, len(refs)), Originals: make(map[string]string, len(refs))}
	seen := make(map[string]bool, len(refs))
	for name, ref := range refs {
		if !secretFieldName.MatchString(name) || !strings.HasPrefix(ref, watchRefPrefix) || len(ref) != len(watchRefPrefix)+64 || seen[ref] {
			return invalid("secret_env requires distinct references and valid environment variable names")
		}
		seen[ref] = true
		b, ok, err := tx.Get(secretRefs(w.Session), ref)
		if err != nil {
			return err
		}
		if !ok {
			return &state.Rejection{Code: "not_found", Message: "a secret reference is unavailable in this session"}
		}
		path := filepath.Join(a.secretDir(w.Session), string(b))
		fi, err := os.Lstat(path)
		if err != nil || !fi.Mode().IsRegular() || time.Since(fi.ModTime()) >= secretKeep || fi.Size() > maxSecretText {
			return &state.Rejection{Code: "not_found", Message: "a secret reference has expired"}
		}
		data, err := os.ReadFile(path)
		if err != nil || len(data) == 0 || len(data) > maxSecretText || strings.ContainsRune(string(data), 0) {
			return invalid("a secret cannot be used in the environment")
		}
		c.Values[name] = string(data)
		c.Originals[ref] = string(b)
	}
	dir := a.watchSecretDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	b, err := json.Marshal(c)
	if err != nil {
		return err
	}
	for ref := range seen {
		if err := tx.Delete(secretRefs(w.Session), ref); err != nil {
			return err
		}
	}
	return writeFile(dir, filepath.Join(dir, w.ID), b)
}

func (a *App) readWatchSecrets(id string) (map[string]string, error) {
	c, err := loadWatchCredentials(filepath.Join(a.watchSecretDir(), id))
	if err != nil {
		return nil, err
	}
	// The runner sees the watch only after reference consumption commits.
	for _, name := range c.Originals {
		_ = os.Remove(filepath.Join(a.secretDir(c.Session), name))
	}
	return c.Values, nil
}

func loadWatchCredentials(path string) (watchCredentials, error) {
	var c watchCredentials
	b, err := os.ReadFile(path)
	if err != nil || len(b) > maxSecretFields*maxSecretText*7 {
		return c, errors.New("cannot read the watch's secrets")
	}
	if err := json.Unmarshal(b, &c); err != nil || len(c.Values) == 0 {
		return c, errors.New("cannot read the watch's secrets")
	}
	return c, nil
}

func (a *App) sweepWatchSecrets(ctx context.Context, live map[string]bool, started time.Time) {
	if a.Secrets == "" {
		return
	}
	dir := a.watchSecretDir()
	entries, _ := os.ReadDir(dir)
	for _, entry := range entries {
		if live[entry.Name()] || entry.IsDir() {
			continue
		}
		// A newly created watch can commit after the scan that supplied ids.
		info, err := entry.Info()
		if err != nil || !info.ModTime().Before(started) {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		c, err := loadWatchCredentials(path)
		if err == nil {
			// A watch cancelled before it ran still owns its consumed
			// originals. Leave usable references from a failed transaction.
			err = a.srv.Update(ctx, func(tx state.Tx) error {
				for ref, name := range c.Originals {
					_, usable, err := tx.Get(secretRefs(c.Session), ref)
					if err != nil {
						return err
					}
					if !usable {
						if err := os.Remove(filepath.Join(a.secretDir(c.Session), name)); err != nil && !errors.Is(err, os.ErrNotExist) {
							return err
						}
					}
				}
				return nil
			})
			if err != nil {
				continue
			}
		}
		_ = os.Remove(path)
	}
}
