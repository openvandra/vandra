package claude

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/openvandra/vandra/internal/bridge"
)

type sealedFile struct {
	root *os.Root
	path string
	size int64
	used time.Time
}

func (f sealedFile) remove() {
	_ = f.root.Remove(f.path)
}

// sealEntries visits dir of root, which never follows a link out of it.
func sealEntries(root *os.Root, dir string, visit func(os.DirEntry)) {
	d, err := root.Open(dir)
	if err != nil {
		return
	}
	defer func() { _ = d.Close() }()
	for {
		batch, err := d.ReadDir(64)
		for _, e := range batch {
			visit(e)
		}
		if err != nil {
			return
		}
	}
}

// Called under a.mu. A publisher owns its ID through directory sync.
func (a *Agent) sweepSeals(now time.Time) {
	if a.Vault == "" {
		return
	}
	sealed := filepath.Join(a.Vault, "sealed")
	if len(bridge.RootID(sealed)) == 0 {
		return
	}
	root, err := os.OpenRoot(sealed)
	if err != nil {
		return
	}
	defer func() { _ = root.Close() }()
	var all []sealedFile
	var total int64
	sealEntries(root, ".", func(entry os.DirEntry) {
		id := entry.Name()
		// An uncertain ID's file may be the only copy of a snapshot whose
		// directory sync failed: it is left until the next start.
		if !validKeptID(id) || !entry.IsDir() || a.sealing[id] || a.unknownSeals[id] {
			return
		}
		dir := id
		if len(bridge.RootID(filepath.Join(sealed, dir))) == 0 {
			return
		}
		var keep []sealedFile
		sealEntries(root, dir, func(e os.DirEntry) {
			if !e.Type().IsRegular() {
				return
			}
			path := filepath.Join(dir, e.Name())
			switch {
			case strings.HasPrefix(e.Name(), ".tmp-"):
				_ = root.Remove(path)
			case strings.HasSuffix(path, ".seal"):
				st, err := e.Info()
				if err != nil {
					return
				}
				file := sealedFile{root, path, st.Size(), st.ModTime()}
				if file.size <= sealOverhead || now.Sub(file.used) > keptTTL {
					file.remove()
					return
				}
				keep = append(keep, file)
				slices.SortFunc(keep, func(a, b sealedFile) int { return b.used.Compare(a.used) })
				if len(keep) > 2 {
					keep[2].remove()
					keep = keep[:2]
				}
			}
		})
		if len(keep) == 0 {
			_ = root.Remove(dir)
		}
		for _, file := range keep {
			index, _ := slices.BinarySearchFunc(all, file, func(a, b sealedFile) int { return b.used.Compare(a.used) })
			all = slices.Insert(all, index, file)
			total += file.size
			for total > maxKeptBytes {
				last := all[len(all)-1]
				last.remove()
				total -= last.size
				all = all[:len(all)-1]
			}
		}
	})
}
