package main

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"regexp"
)

// ramDisk is a folder held in memory alone, for as long as its Node runs.
type ramDisk struct {
	Path    string
	release func()
}

// Close drops the folder with everything in it.
func (r *ramDisk) Close() {
	if r != nil && r.release != nil {
		r.release()
		r.release = nil
	}
}

// ramName is the name of the memory the Exit in dir holds: the same across
// restarts, so that a start finds and drops what an Exit that died left.
func ramName(dir string) string {
	sum := sha256.Sum256([]byte(dir))
	return "vandra-exit-" + hex.EncodeToString(sum[:8])
}

// A crash may leave Claude's project links pointing at a previous
// generation. Match only our own Exit, never a user's project directory.
var ramEngine = regexp.MustCompile(`^(/Volumes/vandra-exit-[0-9a-f]{16}-|/dev/shm/vandra-exit-[0-9a-f]{16}-)[0-9a-f]+(/private)?/agents/claude/engine/`)

func sweepRAMLinks(projects, engine string) {
	own := ramEngine.FindStringSubmatch(engine + "/")
	if own == nil {
		return
	}
	entries, _ := os.ReadDir(projects)
	for _, entry := range entries {
		if entry.Type()&os.ModeSymlink == 0 {
			continue
		}
		link := filepath.Join(projects, entry.Name())
		target, err := os.Readlink(link)
		if err != nil {
			continue
		}
		match := ramEngine.FindStringSubmatch(filepath.Clean(target))
		if match != nil && match[1] == own[1] {
			if _, err := os.Stat(target); os.IsNotExist(err) {
				_ = os.Remove(link)
			}
		}
	}
}
