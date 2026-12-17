package claude

import (
	"log/slog"
	"os"
	"strings"
	"time"
)

// SweepLegacy only removes quarantined sources under a valid persisted epoch.
func SweepLegacy(dir string, now time.Time) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return
	}
	defer func() { _ = root.Close() }()
	epoch, err := readEpoch(root, now)
	if err != nil || !now.After(epoch.Add(keptTTL)) {
		return
	}
	if err = root.Remove(legacyKey); err == nil {
		_ = legacySync(root, legacyBase)
	}
	if now.Before(epoch.Add(24 * time.Hour)) {
		return
	}
	entries, err := legacyList(root, legacyBase)
	if err != nil {
		return
	}
	deleted := 0
	var size int64
	for _, entry := range entries {
		id, trashed := strings.CutPrefix(entry.Name(), ".trash-")
		if !validKeptID(id) || !entry.IsDir() {
			continue
		}
		trash := legacyBase + "/.trash-" + id
		if !trashed {
			if _, err := root.Lstat(trash); !os.IsNotExist(err) {
				continue
			}
			if legacyRename(root, legacyBase+"/"+id, trash) != nil {
				continue
			}
		}
		if legacySync(root, legacyBase) != nil {
			continue
		}
		n := legacySize(root, trash, 0)
		if root.RemoveAll(trash) == nil {
			deleted++
			size += n
		}
	}
	if deleted != 0 {
		_ = legacySync(root, legacyBase)
		slog.Info("legacy kept deleted", "deleted", deleted, "bytes", size)
	}
}

func legacySize(root *os.Root, dir string, depth int) int64 {
	if depth > 32 {
		return 0
	}
	entries, _ := legacyList(root, dir)
	var size int64
	for _, e := range entries {
		path := dir + "/" + e.Name()
		if e.IsDir() {
			size += legacySize(root, path, depth+1)
		} else if st, err := root.Lstat(path); err == nil && st.Mode().IsRegular() {
			size += st.Size()
		}
	}
	return size
}
