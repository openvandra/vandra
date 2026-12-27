//go:build unix

package app

import (
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"syscall"
	"testing"
)

// A descriptor's own name says nothing of the directories of its file.
func TestPathGuardOpenDescriptor(t *testing.T) {
	a := guardApp(t, "")
	a.Uploads = t.TempDir()
	f, err := os.Open(guardWrite(t, a.StateDir, "node.db", "private fixture"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	name := "/dev/fd/" + strconv.Itoa(int(f.Fd()))
	if _, err := os.Stat(name); err != nil {
		t.Skipf("no descriptors by name: %v", err)
	}
	for _, path := range []string{name, guardLink(t, name, filepath.Join(a.Home, "work", "alias"))} {
		guardRead(t, a, path, "forbidden")
		if _, _, err := a.showFile(t.Context(), "", path); rejectionCode(err) != "forbidden" {
			t.Errorf("show %s: %v", path, err)
		}
	}
}

// A file's number names it with no directories at all.
func TestPathGuardFileNumber(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("requires a macOS filesystem")
	}
	a := guardApp(t, "")
	st, err := os.Stat(guardWrite(t, a.StateDir, "node.db", "private fixture"))
	if err != nil {
		t.Fatal(err)
	}
	id := st.Sys().(*syscall.Stat_t)
	guardRead(t, a, filepath.Join("/.vol", strconv.Itoa(int(id.Dev)), strconv.FormatUint(id.Ino, 10)), "forbidden")
}

// A rule can name what only another account may see. It holds for what it
// names, and stops no other read.
func TestPathGuardUnreadableRule(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root sees every directory")
	}
	for _, tc := range []struct{ name, rules, private string }{
		{"path", `{"paths":["~/closed/key"]}`, "closed/key"},
		{"prefix", `{"prefixes":["~/closed/key-"]}`, "closed/key-1"},
		{"default-prefix", "", ".zsh/history"},
		{"default-path", "", ".config/gh/hosts"},
	} {
		for _, mode := range []os.FileMode{0, 0o100} {
			t.Run(tc.name+"-"+strconv.FormatUint(uint64(mode), 8), func(t *testing.T) {
				a := guardApp(t, tc.rules)
				p := guardWrite(t, a.Home, tc.private, "private fixture")
				ok := guardWrite(t, a.Home, "work/readme", "ok")
				closed := filepath.Dir(p)
				if err := os.Chmod(closed, mode); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = os.Chmod(closed, 0o700) })
				guardRead(t, a, ok, "")
				if n := len(guardRead(t, a, filepath.Dir(ok), "").GetEntries()); n != 1 {
					t.Errorf("listed %d entries", n)
				}
				guardRead(t, a, p, "forbidden")
			})
		}
	}
}

// A pipe put in the place of a directory does not hold the listing.
func TestPathGuardDirectoryBecomesPipe(t *testing.T) {
	a := guardApp(t, "")
	dir := filepath.Dir(guardWrite(t, a.Home, "work/readme", "ok"))
	filter := newPathFilter(t.Context(), a)
	checked, err := resolveReadablePath(filter, dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(dir, 0o600); err != nil {
		t.Fatal(err)
	}
	notWaiting(t, func() {
		if out, err := listPathDir(t.Context(), filter, checked, true, pathReadLimits); err == nil {
			t.Errorf("listed a pipe: %v", out)
		}
	})
}
