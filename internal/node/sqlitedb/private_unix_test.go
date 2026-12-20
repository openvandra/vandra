//go:build !windows

package sqlitedb

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPrivateCacheRebuild(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "cache.db")
	for _, v := range []int{1, 1, 2} {
		db, err := OpenCache(path, "CREATE TABLE records (id INTEGER)", v)
		if err != nil {
			t.Fatal(err)
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		if st, err := os.Stat(path); err != nil || st.Mode().Perm() != 0600 {
			t.Fatalf("cache mode: %v %v", st, err)
		}
		if err := os.Chmod(path, 0644); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	if err := PrivateFile(link); err == nil {
		t.Fatal("followed database link")
	}
}
