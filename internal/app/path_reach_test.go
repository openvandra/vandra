package app

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestPathGuardMissingPrivatePath(t *testing.T) {
	a := guardApp(t, `{"paths":["~/unmade"]}`)
	guardWrite(t, a.Home, ".ssh/id_example", "private fixture")
	guardLink(t, filepath.Join(a.Home, ".ssh"), filepath.Join(a.Home, "work", "alias"))
	for _, rel := range []string{".ssh/missing", ".ssh/missing/deeper", "work/alias/missing", "unmade/file", "state/missing", ".zsh_history.missing"} {
		guardRead(t, a, filepath.Join(a.Home, rel), "forbidden")
	}
	guardRead(t, a, filepath.Join(a.Home, "work", "missing"), "not_found")
}

// The active state directory keeps its workspaces wherever it is.
func TestPathGuardStateInDataDirectories(t *testing.T) {
	for _, tc := range []struct{ name, env, dir string }{
		{"data", "", ".local/share/vandra"},
		{"state", "", ".local/state/vandra"},
		{"xdg-data", "XDG_DATA_HOME", "data/vandra"},
		{"xdg-state", "XDG_STATE_HOME", "local/vandra"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := guardApp(t, "")
			a.StateDir = filepath.Join(a.Home, tc.dir)
			a.Scratch = filepath.Join(a.StateDir, "scratch")
			if tc.env != "" {
				t.Setenv(tc.env, filepath.Dir(a.StateDir))
			}
			guardRead(t, a, guardWrite(t, a.Scratch, "one/notes", "ok"), "")
			guardRead(t, a, guardWrite(t, a.StateDir, "identity.key", "private fixture"), "forbidden")
		})
	}
}

func TestPathGuardWindowsLoopbackShares(t *testing.T) {
	for _, p := range []string{
		`\\127.0.0.2\C$\work`, `\\127.9.8.7\share\work`, `\\localhost.\C$\work`, `\\LOCALHOST\share\work`,
		`\\0--1.ipv6-literal.net\C$\work`, `\\0--1.ipv6-literal.net\share`, `\\0.0.0.0\share\work`,
		`\\sub.localhost\share`, `\\wsl$\distribution\mnt\c\work`, `\\wsl.localhost\distribution\mnt\c\work`,
		`\\server\C$\work`, `\\server\admin$\work`,
	} {
		if windowsReadPath(p) {
			t.Errorf("accepted this machine's share %q", p)
		}
	}
	for _, p := range []string{`\\server\share\work`, `\\server\home$\work`, `\\192.0.2.7\share\work`, `\\localhost-backup\share`} {
		if !windowsReadPath(p) {
			t.Errorf("rejected an ordinary share %q", p)
		}
	}
}

// BenchmarkPathGuardHome reads with a home of many entries, most of the
// private directories in it present.
func BenchmarkPathGuardHome(b *testing.B) {
	a := guardApp(b, `{"paths":["~/vault"],"prefixes":["~/keys-"]}`)
	for i := range 400 {
		guardWrite(b, a.Home, fmt.Sprintf("entry-%d/file", i), "ok")
		guardWrite(b, a.Home, fmt.Sprintf("Library/Application Support/app-%d/file", i), "ok")
	}
	for _, name := range []string{".ssh", ".gnupg", ".aws", ".kube", ".docker", ".claude", ".codex", ".pi", ".gemini", ".config/gh", ".config/opencode", ".mozilla"} {
		guardWrite(b, a.Home, name+"/file", "private fixture")
	}
	for _, name := range []string{"Google/Chrome/Default/file", "Firefox/file", "Arc/file"} {
		guardWrite(b, a.Home, "Library/Application Support/"+name, "private fixture")
	}
	work := filepath.Join(a.Home, "work")
	for i := range 300 {
		guardWrite(b, work, fmt.Sprint(i), "ok")
	}
	benchmarkRead(b, a, "file", filepath.Join(work, "1"))
	benchmarkRead(b, a, "listing", work)
	for i := range 20_000 {
		guardWrite(b, a.Home, fmt.Sprintf(".claude/projects/%d/%d", i/200, i), "")
	}
	linked := filepath.Join(work, "linked")
	if err := os.Link(filepath.Join(work, "1"), linked); err != nil {
		b.Fatal(err)
	}
	time.Sleep(3 * time.Second) // directories just changed are read each time
	benchmarkRead(b, a, "linked", linked)
}
