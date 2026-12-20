package claude

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"

	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const legacyEpoch = legacyBase + "/epoch"
const legacyKey = legacyBase + "/native.key.old"

func epochBytes(t time.Time) []byte {
	b := []byte(t.UTC().Format(time.RFC3339Nano))
	sum := sha256.Sum256(b)
	return append(append(b, '\n'), sum[:]...)
}

func readEpoch(root *os.Root, now time.Time) (time.Time, error) {
	raw, err := legacyRead(root, legacyEpoch, 128)
	if err != nil {
		return time.Time{}, err
	}
	date, _, _ := bytes.Cut(raw, []byte{'\n'})
	epoch, err := time.Parse(time.RFC3339Nano, string(date))
	if err != nil || epoch.IsZero() || epoch.After(now) || !bytes.Equal(raw, epochBytes(epoch)) {
		return time.Time{}, os.ErrInvalid
	}
	return epoch, legacySync(root, legacyEpoch, legacyBase)
}

func legacyMkdir(root *os.Root, path string) error {
	if err := root.Mkdir(path, 0700); err != nil && !os.IsExist(err) {
		return err
	}
	if err := legacyDirs(root, path); err != nil {
		return err
	}
	return legacySync(root, path, filepath.Dir(path))
}

func legacyTemps(root *os.Root, dir string) error {
	entries, err := legacyList(root, dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if id, ok := strings.CutPrefix(e.Name(), ".tmp-"); ok && validKeptID(id) && e.Type().IsRegular() {
			if err := root.Remove(filepath.Join(dir, e.Name())); err != nil {
				return err
			}
		}
	}
	return nil
}

// PrepareLegacy runs while the Exit holds the vault lock, before plugins start.
// A failed durability step disables claims for this process.
func PrepareLegacy(dir string, now time.Time) []string {
	// v0.2.89 recorded each run's work under --dir as given: its old
	// root is compared as that string, never resolved.
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil
	}
	defer func() { _ = root.Close() }()
	source, err := legacyList(root, legacyKept)
	if err != nil && !os.IsNotExist(err) {
		return nil
	}
	ids := map[string]bool{}
	for _, e := range source {
		if validKeptID(e.Name()) && e.IsDir() {
			ids[e.Name()] = true
		}
	}
	dest, err := legacyList(root, legacyBase)
	if err != nil && !os.IsNotExist(err) {
		return nil
	}
	for _, e := range dest {
		if validKeptID(e.Name()) && e.IsDir() {
			ids[e.Name()] = true
		}
	}
	if len(ids) == 0 {
		SweepLegacy(dir, now)
		return nil
	}
	if legacyMkdir(root, legacyBase) != nil || legacyTemps(root, legacyBase) != nil {
		return nil
	}
	epoch, err := readEpoch(root, now)
	if os.IsNotExist(err) {
		if legacyRecord(root, legacyEpoch, epochBytes(now)) != nil {
			return nil
		}
		epoch = now
	} else if errors.Is(err, os.ErrInvalid) {
		slog.Warn("legacy epoch corrupt")
		return nil
	} else if err != nil {
		// Unreadable or unsynced, not corrupt: no claims this start.
		slog.Warn("legacy epoch unavailable")
		return nil
	}
	defer SweepLegacy(dir, now)
	if !now.Before(epoch.Add(24 * time.Hour)) {
		return nil
	}
	old := legacyEngine + "/native.key"
	_, srcErr := root.Lstat(old)
	_, dstErr := root.Lstat(legacyKey)
	validKey := false
	switch {
	case srcErr == nil && os.IsNotExist(dstErr):
		if legacyDirs(root, legacyEngine) != nil {
			return nil
		}
		st, err := root.Lstat(old)
		if err != nil || !st.Mode().IsRegular() || legacyRename(root, old, legacyKey) != nil {
			return nil
		}
		validKey = true
	case os.IsNotExist(srcErr) && dstErr == nil:
		if legacySync(root, legacyBase, legacyEngine) != nil {
			return nil
		}
		validKey = true
	}
	var accepted []string
	rejected := 0
	for id := range ids {
		if err := prepareLegacyID(root, id, filepath.Join(dir, legacyEngine)); err != nil {
			rejected++
		} else {
			accepted = append(accepted, id)
		}
	}
	if rejected != 0 || !validKey {
		slog.Warn("legacy kept unavailable", "count", rejected)
	}
	if !validKey || now.After(epoch.Add(keptTTL)) {
		return nil
	}
	return accepted
}

func prepareLegacyID(root *os.Root, id, oldRoot string) error {
	src := legacyKept + "/" + id
	dir := legacyBase + "/" + id
	dst := dir + "/src"
	if err := legacyMkdir(root, dir); err != nil {
		return err
	}
	_, s := root.Lstat(src)
	_, q := root.Lstat(dst)
	switch {
	case s == nil && os.IsNotExist(q):
		if err := legacyDirs(root, src); err != nil {
			return err
		}
		if err := legacyRename(root, src, dst); err != nil {
			return err
		}
	case os.IsNotExist(s) && q == nil:
		if err := legacySync(root, dir, legacyBase, legacyKept); err != nil {
			return err
		}
	default:
		return os.ErrExist
	}
	if err := legacyTemps(root, dir); err != nil {
		return err
	}
	current := legacyManifest{ID: id, OldRoot: oldRoot}
	if err := current.scan(root, dst, "", 0); err != nil {
		return err
	}
	current.Snap = current.digest()
	path := dir + "/manifest.json"
	raw, err := legacyRead(root, path, maxManifest)
	if err == nil {
		var previous legacyManifest
		if json.Unmarshal(raw, &previous) == nil && previous.Snap == previous.digest() {
			if previous.Snap != current.Snap {
				return os.ErrInvalid
			}
			return legacySync(root, path, dir)
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	b, err := json.Marshal(current)
	if err != nil || len(b) > maxManifest {
		return os.ErrInvalid
	}
	return legacyRecord(root, path, b)
}
