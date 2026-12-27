package app

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPathGuardWindowsReadNames(t *testing.T) {
	for _, p := range []string{`C:\`, `c:\work\notes`, `\\server\share\work`, `C:\Work\MYFILE~1.TXT`} {
		if !windowsReadPath(p) {
			t.Errorf("rejected ordinary path %q", p)
		}
	}
	for _, p := range []string{`\\LOCALHOST\c$\work`, `\\127.0.0.1\C$\work`, `\\?\C:\work`, `\\?\UNC\server\share\work`, `\\.\C:\work`, `C:\work\file:other`} {
		if windowsReadPath(p) {
			t.Errorf("accepted ambiguous path %q", p)
		}
	}
	// Model a directory lookup that returns the long name's identity even
	// though its spelling differs. Only Windows can supply a real 8.3 alias.
	a := guardApp(t, `{"paths":["~/Long Private Folder"]}`)
	p := guardWrite(t, a.Home, "Long Private Folder/file", "fixture")
	st, err := os.Stat(filepath.Dir(p))
	if err != nil {
		t.Fatal(err)
	}
	g := newPathFilter(t.Context(), a)
	alias := filepath.Join(a.Home, "LONGPR~1")
	if g == nil || !g.blocked(alias, st, true) {
		t.Error("accepted alternate spelling for the same directory")
	}
	ordinary := guardWrite(t, a.Home, "NORMAL~1/file", "ok")
	guardRead(t, a, ordinary, "")
}

func TestPathGuardStateExceptions(t *testing.T) {
	a := guardApp(t, `{"paths":["~/state/scratch/private"]}`)
	a.Scratch = filepath.Join(a.StateDir, "scratch")
	a.Worktrees = filepath.Join(a.StateDir, "worktrees")
	for _, dir := range []string{a.Scratch, a.Worktrees} {
		guardRead(t, a, guardWrite(t, dir, "ok", "ok"), "")
	}
	guardRead(t, a, guardWrite(t, a.Scratch, "private", "fixture"), "forbidden")
	guardRead(t, a, guardWrite(t, a.StateDir, "scratch-old/file", "fixture"), "forbidden")
}

func TestPathGuardPrefixBudget(t *testing.T) {
	a := guardApp(t, `{"prefixes":["~/key-"]}`)
	p := guardWrite(t, a.Home, "notes", "ok")
	original := pathReadLimits
	t.Cleanup(func() { pathReadLimits = original })
	pathReadLimits.scan = 1
	guardRead(t, a, p, "forbidden")
}

func TestPathGuardFileIdentityRequired(t *testing.T) {
	a := guardApp(t, "")
	p := guardWrite(t, a.Home, "notes", "ok")
	original := stampFile
	t.Cleanup(func() { stampFile = original })
	stampFile = func(*os.File, os.FileInfo) (fileID, bool) { return fileID{}, false }
	guardRead(t, a, p, "forbidden")
}

func TestPathGuardNewProtectionDuringOpen(t *testing.T) {
	a := guardApp(t, `{"prefixes":["~/key-"]}`)
	p := guardWrite(t, a.Home, "ordinary/file", "ok")
	dir := filepath.Dir(p)
	filter := newPathFilter(t.Context(), a)
	checked, err := resolveReadablePath(filter, dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(dir, filepath.Join(a.Home, "key-current")); err != nil {
		t.Fatal(err)
	}
	if out, err := listPathDir(t.Context(), filter, checked, true, pathReadLimits); rejectionCode(err) != "forbidden" || out != nil {
		t.Errorf("directory acquired a protected name: %v, %v", out, err)
	}
}

func TestPathGuardOrdinaryLinks(t *testing.T) {
	a := guardApp(t, `{"prefixes":["~/key-"],"paths":["~/vault"]}`)
	p := guardWrite(t, a.Home, "vault-public/readme", "ok")
	dir := filepath.Join(a.Home, "key")
	if err := os.Symlink(filepath.Dir(p), dir); err != nil {
		t.Fatal(err)
	}
	guardRead(t, a, filepath.Join(dir, "readme"), "")
	if entries := guardRead(t, a, dir, "").GetEntries(); len(entries) != 1 || entries[0].GetName() != "readme" {
		t.Error("ordinary link must preserve readable directory entries")
	}
}
