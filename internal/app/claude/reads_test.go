package claude

import (
	"bufio"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
)

// readsOf are what the fake Claude Code logged its model reading, of the
// requests that read marker.
func readsOf(t *testing.T, log, marker string) [][]string {
	t.Helper()
	f, err := os.Open(log)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	var reads [][]string
	lines := bufio.NewScanner(f)
	lines.Buffer(nil, 1<<20)
	for lines.Scan() {
		var read []string
		if err := json.Unmarshal(lines.Bytes(), &read); err != nil {
			t.Fatal(err)
		}
		if slices.ContainsFunc(read, func(m string) bool { return strings.Contains(m, marker) }) {
			reads = append(reads, read)
		}
	}
	return reads
}
