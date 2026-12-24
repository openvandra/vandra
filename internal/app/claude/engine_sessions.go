package claude

import (
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// removeSessionRecords removes what Claude Code process pid recorded of
// itself in sessions: <pid>.json and <pid>.<hash>.key, metadata of the
// process, never of a turn. An Exit removes them as its run ends, from a
// folder it may share with the person's own Claude Code: only names of
// exactly that pid, only regular files. A failure is logged, not the
// turn's.
func removeSessionRecords(sessions string, pid int) {
	if sessions == "" || pid <= 0 {
		return
	}
	entries, err := os.ReadDir(sessions)
	if err != nil {
		return
	}
	prefix := strconv.Itoa(pid) + "."
	for _, e := range entries {
		name := e.Name()
		rest, ok := strings.CutPrefix(name, prefix)
		if !ok || rest != "json" && (!strings.HasSuffix(rest, ".key") || strings.Contains(strings.TrimSuffix(rest, ".key"), ".")) {
			continue
		}
		path := filepath.Join(sessions, name)
		if st, err := os.Lstat(path); err != nil || !st.Mode().IsRegular() {
			continue
		}
		if err := os.Remove(path); err != nil {
			slog.Warn("Exit session record not removed")
		}
	}
}
