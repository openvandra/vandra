package claude

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// keptStore owns live run directories and their project links. No transcript
// or conversation metadata survives a run here.
type keptStore struct{ root, projects string }

func (s keptStore) dir(id string) string { return filepath.Join(s.root, "kept", id) }
func (s keptStore) link(id string) string {
	return filepath.Join(s.projects, projectFolder(filepath.Join(s.dir(id), "work")))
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
