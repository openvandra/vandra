package pi

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLastCompactionIsTheOneJustWritten(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.jsonl")
	lines := `{"type":"session","id":"s"}
{"type":"compaction","id":"c1","firstKeptEntryId":"k1","summary":"old"}
{"type":"message","id":"m1"}
{"type":"compaction","id":"c2","firstKeptEntryId":"k2","summary":"new"}
`
	if err := os.WriteFile(path, []byte(lines), 0o600); err != nil {
		t.Fatal(err)
	}
	for kept, want := range map[string]string{"k2": "c2", "k1": "c1", "k3": ""} {
		if got := lastCompaction(path, kept); got != want {
			t.Errorf("kept from %s: %q, want %q", kept, got, want)
		}
	}
	if got := lastCompaction(filepath.Join(t.TempDir(), "none"), "k2"); got != "" {
		t.Errorf("no file: %q", got)
	}
}
