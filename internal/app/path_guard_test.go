package app

import (
	"context"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func guardApp(t testing.TB, rules string) *App {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"CLAUDE_CONFIG_DIR", "CODEX_HOME", "PI_CODING_AGENT_DIR", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME"} {
		t.Setenv(name, "")
	}
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("AppData", home)
	a := &App{Home: home, StateDir: filepath.Join(home, "state")}
	if rules != "" {
		guardWrite(t, a.StateDir, privatePathsFileName, rules)
	}
	return a
}

func guardWrite(t testing.TB, dir, name, body string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func guardRead(t *testing.T, a *App, p string, want string) *apppb.PathInfo {
	t.Helper()
	peer := keywire.Peer{Role: keywire.RoleMember}
	got, err := queryPathRead(t, a, newPathFiles(), peer, &apppb.ReadPath{Path: p, Hidden: true})
	if (want == "" && err != nil) || (want != "" && rejectionCode(err) != want) {
		t.Errorf("read %q: got %v, want rejection %q", p, err, want)
	}
	return got
}

func TestPathGuardPrefixTargets(t *testing.T) {
	for _, tc := range []struct{ name, link string }{
		{"configured", "keys-archive"},
		{"history", ".ZSH_HISTORY.old"},
		{"browser", "Library/Application Support/Google/Chrome Beta"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := guardApp(t, `{"prefixes":["~/keys-"]}`)
			p := guardWrite(t, a.Home, "vault/child/info", "fixture")
			target := filepath.Join(a.Home, "vault")
			link := filepath.Join(a.Home, tc.link)
			if err := os.MkdirAll(filepath.Dir(link), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, link); err != nil {
				t.Fatal(err)
			}
			ok := guardWrite(t, a.Home, "work/readme", "ok")
			if err := os.Symlink(p, filepath.Join(a.Home, "work", "alias")); err != nil {
				t.Fatal(err)
			}
			for _, path := range []string{link, target, p, filepath.Join(a.Home, "work", "alias")} {
				guardRead(t, a, path, "forbidden")
			}
			guardRead(t, a, ok, "")
			guardRead(t, a, guardWrite(t, a.Home, "vault-next/info", "ok"), "")
			list := guardRead(t, a, filepath.Dir(ok), "")
			if got := list.GetEntries(); len(got) != 1 || got[0].GetName() != "readme" {
				t.Error("listing must contain only the ordinary file")
			}
		})
	}
}

func TestPathGuardHardLinks(t *testing.T) {
	a := guardApp(t, `{"paths":["~/exact","~/folder"],"prefixes":["~/backup-"]}`)
	ok := guardWrite(t, a.Home, "work/ok", "fixture")
	for i, name := range []string{"exact", "folder/nested/notes", "backup-last", ".kube/data", "state/data", "state/private-paths.json"} {
		p := filepath.Join(a.Home, name)
		if i != 5 {
			guardWrite(t, a.Home, name, "fixture")
		}
		link := filepath.Join(filepath.Dir(ok), fmt.Sprint(i))
		if err := os.Link(p, link); err != nil {
			t.Fatal(err)
		}
		guardRead(t, a, link, "forbidden")
	}
	if entries := guardRead(t, a, filepath.Dir(ok), "").GetEntries(); len(entries) != 1 || entries[0].GetName() != "ok" {
		t.Error("private links in directory listing")
	}
}

func TestPathGuardRefreshBeforeBlob(t *testing.T) {
	a := guardApp(t, `{"prefixes":["~/keys-"]}`)
	p := guardWrite(t, a.Home, "notes", "fixture")
	peer := keywire.Peer{Role: keywire.RoleMember}
	files := newPathFiles()
	info, err := queryPathRead(t, a, files, peer, &apppb.ReadPath{Path: p})
	if err != nil {
		t.Fatal(err)
	}
	b := fileBlobs{a, files}
	r, ok, err := b.OpenBlob(t.Context(), peer, info.GetBlob(), nil)
	if err != nil || !ok {
		t.Fatalf("first open: %v", err)
	}
	_ = r.Close()
	if err := os.Symlink(p, filepath.Join(a.Home, "keys-latest")); err != nil {
		t.Fatal(err)
	}
	r, ok, err = b.OpenBlob(t.Context(), peer, info.GetBlob(), nil)
	if r != nil {
		_ = r.Close()
	}
	if ok || rejectionCode(err) != "forbidden" {
		t.Fatalf("cached open after protection changed: ok=%v err=%v", ok, err)
	}
}

func TestPathGuardDirectoryChange(t *testing.T) {
	a := guardApp(t, `{"paths":["~/vault"]}`)
	guardWrite(t, a.Home, "vault/file", "fixture")
	p := filepath.Join(a.Home, "work")
	if err := os.Mkdir(p, 0o700); err != nil {
		t.Fatal(err)
	}
	filter := newPathFilter(t.Context(), a)
	real, err := resolveReadablePath(filter, p)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(a.Home, "vault"), p); err != nil {
		t.Fatal(err)
	}
	if out, err := listPathDir(t.Context(), filter, real, true, pathReadLimits); err == nil || out != nil {
		t.Error("returned directory information after the checked directory changed")
	}
}

func TestPathGuardMetadataUsesOpenedFile(t *testing.T) {
	a := guardApp(t, `{"paths":["~/vault"]}`)
	p := guardWrite(t, a.Home, "image", "text")
	private := filepath.Join(a.Home, "vault")
	f, err := os.Create(private)
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(f, image.NewRGBA(image.Rect(0, 0, 4, 5))); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	original := stampFile
	t.Cleanup(func() { stampFile = original })
	swapped := false
	stampFile = func(f *os.File, info os.FileInfo) (fileID, bool) {
		if !swapped && f.Name() == p {
			swapped = true
			if err := os.Rename(p, p+".old"); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(private, p); err != nil {
				t.Fatal(err)
			}
		}
		return original(f, info)
	}
	got, err := queryPathRead(t, a, newPathFiles(), keywire.Peer{Role: keywire.RoleMember}, &apppb.ReadPath{Path: p})
	if !swapped || err == nil && (got.GetMediaType() == "image/png" || got.GetWidth() != 0 || got.GetHeight() != 0) {
		t.Errorf("expected original metadata or rejection, got %v, %v", got, err)
	}
}

func TestPathGuardUnresolvedRule(t *testing.T) {
	a := guardApp(t, `{"prefixes":["~/key-"]}`)
	p := guardWrite(t, a.Home, "notes", "ok")
	link := filepath.Join(a.Home, "key-loop")
	if err := os.Symlink(link, link); err != nil {
		t.Fatal(err)
	}
	// What it protects cannot be told, so it could be anything.
	guardRead(t, a, p, "forbidden")
	guardRead(t, a, link, "forbidden")
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	guardRead(t, a, p, "")
}

func TestPathGuardDarwinAliases(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("requires a macOS filesystem")
	}
	a := guardApp(t, `{"paths":["~/Résumé","~/store"],"prefixes":["~/café-"]}`)
	for _, tc := range []struct{ name, original, alias string }{
		{"data-volume", "store", "/System/Volumes/Data" + a.Home + "/store"},
		{"case", "store", a.Home + "/STORE"},
		{"decomposed", "Résumé", a.Home + "/Re\u0301sume\u0301"},
		{"long-s", "store", a.Home + "/ſtore"},
		{"prefix", "café-old", a.Home + "/cafe\u0301-old"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := guardWrite(t, a.Home, tc.original+"/notes", "fixture")
			alias := filepath.Join(tc.alias, "notes")
			st, err := os.Stat(p)
			if err != nil {
				t.Fatal(err)
			}
			alt, err := os.Stat(alias)
			if err != nil || !os.SameFile(st, alt) {
				t.Skipf("not an alias on this volume: %v", err)
			}
			guardRead(t, a, alias, "forbidden")
			guardRead(t, a, tc.alias, "forbidden")
		})
	}
}

func TestPathGuardWindowsRules(t *testing.T) {
	for _, tc := range []struct{ name, home, rule, want string }{
		{"extended-drive-home", `\\?\C:\Homes\Example`, "~/vault", `C:\Homes\Example\vault`},
		{"extended-unc-home", `\\?\UNC\server\share\Example`, `~\vault`, `\\server\share\Example\vault`},
		{"localhost-share", "", `\\localhost\C$\Homes\Example\vault`, `C:\Homes\Example\vault`},
		{"case", "", `c:\Homes\EXAMPLE\vault`, `C:\Homes\Example\vault`},
		{"ordinary-share", "", `\\server\share\vault`, `\\server\share\vault`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := expandConfiguredPathForOS(tc.home, tc.rule, true)
			if err != nil || !strings.EqualFold(got, tc.want) {
				t.Errorf("got %q, %v, want %q", got, err, tc.want)
			}
		})
	}
	for _, bad := range []string{`\\?\C:\vault`, `\\.\C:\vault`, `\\?\UNC\server\share\vault`} {
		if _, err := expandConfiguredPathForOS("", bad, true); err == nil {
			t.Errorf("accepted device namespace in config: %q", bad)
		}
	}
}

func BenchmarkPathGuard(b *testing.B) {
	a := guardApp(b, `{"paths":["~/vault"],"prefixes":["~/keys-"]}`)
	guardWrite(b, a.Home, "vault/example", "private")
	work := filepath.Join(a.Home, "work")
	for i := range 300 {
		guardWrite(b, work, fmt.Sprint(i), "ok")
	}
	benchmarkRead(b, a, "file", filepath.Join(work, "1"))
	benchmarkRead(b, a, "listing", work)
}

func benchmarkRead(b *testing.B, a *App, name, path string) {
	b.Run(name, func(b *testing.B) {
		q, err := proto.Marshal(&apppb.ReadPath{Path: path})
		if err != nil {
			b.Fatal(err)
		}
		h := fileReader{a, newPathFiles()}
		peer := keywire.Peer{Role: keywire.RoleMember}
		b.ReportAllocs()
		for b.Loop() {
			if _, err := h.Query(context.Background(), peer, q); err != nil {
				b.Fatal(err)
			}
		}
	})
}
