package claude

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const legacyBase = "vault/claude/legacy"
const legacyEngine = "agents/claude/engine"
const legacyKept = legacyEngine + "/kept"
const maxManifest = 4 << 20

type legacyEntry struct {
	Path   string      `json:"path"`
	Mode   os.FileMode `json:"mode"`
	Type   string      `json:"type"`
	Size   int64       `json:"size"`
	Digest [32]byte    `json:"sha256"`
}
type legacyManifest struct {
	ID      string        `json:"id"`
	OldRoot string        `json:"old_root"`
	Entries []legacyEntry `json:"entries"`
	Snap    [32]byte      `json:"snap"`
}

func legacyDirs(root *os.Root, path string) error {
	for path != "." {
		st, err := root.Lstat(path)
		if err != nil {
			return err
		}
		if !st.IsDir() {
			return os.ErrInvalid
		}
		path = filepath.Dir(path)
	}
	return nil
}

func legacyFile(root *os.Root, path string) (*os.File, error) {
	if err := legacyDirs(root, filepath.Dir(path)); err != nil {
		return nil, err
	}
	st, err := root.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, os.ErrInvalid
	}
	f, err := root.Open(path)
	if err != nil {
		return nil, err
	}
	now, err := f.Stat()
	if err != nil || !os.SameFile(st, now) {
		_ = f.Close()
		return nil, os.ErrInvalid
	}
	return f, nil
}

func legacyRead(root *os.Root, path string, limit int64) ([]byte, error) {
	f, err := legacyFile(root, path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if int64(len(b)) > limit {
		return nil, os.ErrInvalid
	}
	return b, err
}

func legacySync(root *os.Root, paths ...string) error {
	for _, path := range paths {
		f, err := root.Open(path)
		if err != nil {
			return err
		}
		if err = errors.Join(f.Sync(), f.Close()); err != nil {
			return err
		}
	}
	return nil
}

func legacyRename(root *os.Root, from, to string) error {
	if err := root.Rename(from, to); err != nil {
		return err
	}
	return legacySync(root, filepath.Dir(from), filepath.Dir(to))
}

func legacyRecord(root *os.Root, path string, data []byte) error {
	tmp := filepath.Join(filepath.Dir(path), ".tmp-"+newID())
	f, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer func() { _ = root.Remove(tmp) }()
	_, err = f.Write(data)
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	check, err := legacyRead(root, tmp, int64(len(data)))
	if err != nil || !bytes.Equal(check, data) {
		return os.ErrInvalid
	}
	return legacyRename(root, tmp, path)
}

func legacyList(root *os.Root, dir string) ([]os.DirEntry, error) {
	if err := legacyDirs(root, dir); err != nil {
		return nil, err
	}
	f, err := root.Open(dir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	entries, err := f.ReadDir(4097)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	if len(entries) > 4096 {
		return nil, os.ErrInvalid
	}
	slices.SortFunc(entries, func(a, b os.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
	return entries, nil
}

func (m *legacyManifest) digest() [32]byte {
	copy := *m
	copy.Snap = [32]byte{}
	b, _ := json.Marshal(copy)
	return sha256.Sum256(b)
}

func (m *legacyManifest) scan(root *os.Root, base, rel string, depth int) error {
	if depth > 32 {
		return os.ErrInvalid
	}
	entries, err := legacyList(root, filepath.Join(base, rel))
	if err != nil {
		return err
	}
	for _, entry := range entries {
		name := filepath.Join(rel, entry.Name())
		if len(m.Entries) >= 4096 || len(name) > 512 {
			return os.ErrInvalid
		}
		path := filepath.Join(base, name)
		st, err := root.Lstat(path)
		if err != nil {
			return err
		}
		item := legacyEntry{Path: name, Mode: st.Mode(), Size: st.Size(), Type: "file"}
		switch {
		case st.IsDir():
			item.Type = "dir"
			m.Entries = append(m.Entries, item)
			if err = m.scan(root, base, name, depth+1); err != nil {
				return err
			}
		case st.Mode().IsRegular():
			f, err := legacyFile(root, path)
			if err != nil {
				return err
			}
			h := sha256.New()
			n, err := io.Copy(h, io.LimitReader(f, st.Size()+1))
			_ = f.Close()
			if err != nil || n != st.Size() {
				return os.ErrInvalid
			}
			copy(item.Digest[:], h.Sum(nil))
			m.Entries = append(m.Entries, item)
		default:
			return os.ErrInvalid
		}
	}
	return nil
}
