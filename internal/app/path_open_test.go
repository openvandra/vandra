package app

import (
	"os"
	"path/filepath"
	"testing"
)

// What is opened is what was checked, whatever takes its place in between.
func TestPathGuardFileReplaced(t *testing.T) {
	for name, place := range map[string]func(private, path string) error{
		"link":      func(private, path string) error { return os.Symlink(private, path) },
		"hard-link": func(private, path string) error { return os.Link(private, path) },
		"directory": func(_, path string) error { return os.Mkdir(path, 0o700) },
	} {
		t.Run(name, func(t *testing.T) {
			a := guardApp(t, "")
			private := guardWrite(t, a.Home, ".ssh/id_example", "private fixture")
			path := guardWrite(t, a.Home, "work/readme", "ok")
			filter := newPathFilter(t.Context(), a)
			checked, err := resolveReadablePath(filter, path)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(path, filepath.Join(a.Home, "work", "moved")); err != nil {
				t.Fatal(err)
			}
			if err := place(private, path); err != nil {
				t.Fatal(err)
			}
			if f, _, err := checked.open(t.Context(), filter); err == nil {
				_ = f.Close()
				t.Error("opened what took the file's place")
			}
		})
	}
}

// A private name given to an open file before it is checked again counts.
func TestPathGuardLinkedDuringOpen(t *testing.T) {
	a := guardApp(t, "")
	path := guardWrite(t, a.Home, "work/readme", "ok")
	guardWrite(t, a.Home, ".ssh/id_example", "private fixture")
	filter := newPathFilter(t.Context(), a)
	checked, err := resolveReadablePath(filter, path)
	if err != nil {
		t.Fatal(err)
	}
	f, info, err := openRegular(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	guardHardLink(t, path, filepath.Join(a.Home, ".ssh", "copy"))
	if _, err := checked.recheck(t.Context(), filter, f, info); rejectionCode(err) != "forbidden" {
		t.Errorf("recheck: %v", err)
	}
}
