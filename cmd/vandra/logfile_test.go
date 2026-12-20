package main

import (
	"os"
	"path/filepath"
	"runtime"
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

func TestLogFileTightenedOnOpen(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("modes are POSIX")
	}
	path := filepath.Join(t.TempDir(), "exit.log")
	if err := os.WriteFile(path, []byte("old\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	l, err := openLog(path, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.f.Close() }()
	if st, err := os.Stat(path); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatal("log left readable by others")
	}
}
