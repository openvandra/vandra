package claude

import (
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/Bowl42/vandra/internal/app/internal/bridgeconv"
)

const maxKeptState = 1 << 20

// keptStore contains the storage policy for native runs. The engine matches
// conversation states; this store owns only directories and metadata beside
// opaque Claude Code files, which it never edits.
type keptStore struct{ root, projects string }

func (s keptStore) dir(id string) string { return filepath.Join(s.root, "kept", id) }
func (s keptStore) link(id string) string {
	return filepath.Join(s.projects, projectFolder(filepath.Join(s.dir(id), "work")))
}

func (s keptStore) load() []*keptRun {
	entries, _ := os.ReadDir(filepath.Join(s.root, "kept"))
	var runs []*keptRun
	for _, e := range entries {
		if !e.IsDir() || !validKeptID(e.Name()) {
			continue
		}
		f, err := os.Open(filepath.Join(s.dir(e.Name()), "state.json"))
		var b []byte
		if err == nil {
			b, err = io.ReadAll(io.LimitReader(f, maxKeptState+1))
			_ = f.Close()
		}
		var k keptRun
		if err != nil || len(b) > maxKeptState || json.Unmarshal(b, &k) != nil || k.ID != e.Name() || !k.Ready || k.State.Digest == "" || len(k.State.Pending) != 0 {
			s.remove(e.Name())
			continue
		}
		runs = append(runs, &k)
	}
	return runs
}

func (s keptStore) save(k *keptRun) error {
	record := *k
	if !record.Ready {
		record.State = bridgeconv.State{}
	}
	b, err := json.Marshal(record)
	if err != nil {
		return err
	}
	if len(b) > maxKeptState {
		return errors.New("claude: native conversation metadata exceeds its limit")
	}
	path := filepath.Join(s.dir(k.ID), "state.json")
	if err := os.WriteFile(path+".tmp", b, 0o600); err != nil {
		return err
	}
	return os.Rename(path+".tmp", path)
}

func (s keptStore) remove(id string) {
	_ = os.Remove(s.link(id))
	_ = os.RemoveAll(s.dir(id))
}

func (s keptStore) size(id string) int64 {
	var size int64
	_ = filepath.WalkDir(s.dir(id), func(_ string, e fs.DirEntry, err error) error {
		if err == nil && e.Type().IsRegular() {
			if info, err := e.Info(); err == nil {
				size += info.Size()
			}
		}
		return nil
	})
	return size
}

func validKeptID(id string) bool {
	if len(id) != 36 {
		return false
	}
	for i, c := range id {
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if c != '-' {
				return false
			}
			continue
		}
		if !strings.ContainsRune("0123456789abcdef", c) {
			return false
		}
	}
	return true
}
