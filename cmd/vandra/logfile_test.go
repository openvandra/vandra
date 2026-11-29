package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLogFileKeepsToItsSize(t *testing.T) {
	path := filepath.Join(t.TempDir(), "logs", "node.log")
	l, err := openLog(path, 100)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.f.Close() })
	line := strings.Repeat("x", 39) + "\n"
	for range 10 {
		if _, err := l.Write([]byte(line)); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range []string{path, path + ".1"} {
		st, err := os.Stat(p)
		if err != nil || st.Size() > 100 || !privateMode(st.Mode()) {
			t.Fatalf("%s: %v, %v", p, st, err)
		}
	}
	entries, _ := os.ReadDir(filepath.Dir(path))
	if len(entries) != 2 {
		t.Fatalf("%d files", len(entries))
	}
}
