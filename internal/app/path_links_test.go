package app

import (
	"os"
	"path/filepath"
	"testing"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/vandra/internal/apppb"
)

func guardHardLink(t testing.TB, target, link string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(link), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(target, link); err != nil {
		t.Fatal(err)
	}
	return link
}

// Package managers link the files of a project from a store, and backups
// from one another: they are read and listed as any others are.
func TestPathGuardOrdinaryHardLinks(t *testing.T) {
	a := guardApp(t, "")
	a.Uploads = t.TempDir()
	a.Worktrees = filepath.Join(a.StateDir, "worktrees")
	guardWrite(t, a.Home, ".ssh/id_example", "private fixture")
	stored := guardWrite(t, a.Home, "store/package/index.js", "ok")
	for _, project := range []string{filepath.Join(a.Home, "work"), a.Worktrees} {
		linked := guardHardLink(t, stored, filepath.Join(project, "node_modules/package/index.js"))
		peer, files := keywire.Peer{Role: keywire.RoleMember}, newPathFiles()
		info, err := queryPathRead(t, a, files, peer, &apppb.ReadPath{Path: linked})
		if err != nil {
			t.Fatalf("read a linked file: %v", err)
		}
		r, ok, err := (fileBlobs{a, files}).OpenBlob(t.Context(), peer, info.GetBlob(), nil)
		if err != nil || !ok {
			t.Fatalf("open a linked file: %v", err)
		}
		_ = r.Close()
		if _, _, err := a.showFile(t.Context(), "", linked); err != nil {
			t.Errorf("show a linked file: %v", err)
		}
		if entries := guardRead(t, a, filepath.Dir(linked), "").GetEntries(); len(entries) != 1 || entries[0].GetName() != "index.js" {
			t.Errorf("listing left out a linked file: %v", entries)
		}
	}
	// One more name, in a private directory, makes it private everywhere.
	guardHardLink(t, stored, filepath.Join(a.Home, ".ssh", "copy"))
	guardRead(t, a, stored, "forbidden")
	guardRead(t, a, filepath.Join(a.Worktrees, "node_modules/package/index.js"), "forbidden")
}

// A file still open after its other name goes is known by the one it has.
func TestPathGuardHardLinkOfARemovedName(t *testing.T) {
	a := guardApp(t, "")
	first := guardWrite(t, a.Home, "work/first", "ok")
	second := guardHardLink(t, first, filepath.Join(a.Home, "work", "second"))
	third := guardHardLink(t, first, filepath.Join(a.Home, "other", "third"))
	guardRead(t, a, first, "")
	if err := os.Remove(first); err != nil {
		t.Fatal(err)
	}
	guardRead(t, a, second, "")
	guardRead(t, a, third, "")
}
