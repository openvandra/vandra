package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func writeFiles(t testing.TB, dir string, names ...string) {
	t.Helper()
	for _, name := range names {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("fixture\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func queryFiles(t *testing.T, a *App, q *apppb.FindFiles) *apppb.FoundFiles {
	t.Helper()
	args, err := proto.Marshal(q)
	if err != nil {
		t.Fatal(err)
	}
	b, err := (filer{a}).Query(context.Background(), keywire.Peer{}, args)
	if err != nil {
		t.Fatal(err)
	}
	var out apppb.FoundFiles
	if err := proto.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	return &out
}

func filePaths(files []*apppb.FoundFile) []string {
	paths := make([]string, len(files))
	for i, f := range files {
		paths[i] = f.GetPath()
	}
	return paths
}

func filesGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	args = append([]string{"-C", dir, "-c", "core.hooksPath=/dev/null", "-c", "commit.gpgsign=false", "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid"}, args...)
	if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
}

func TestFilesGit(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	dir := t.TempDir()
	filesGit(t, dir, "init")
	writeFiles(t, dir, "tracked.txt", "sub/Tracked.ts", "kept.log")
	filesGit(t, dir, "add", ".")
	filesGit(t, dir, "commit", "-m", "test: add synthetic fixtures")
	if err := os.WriteFile(filepath.Join(dir, ".gitignore"), []byte("*.log\nout/\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	writeFiles(t, dir, "fresh.txt", "ignored.log", "out/ignored.txt", "sub/Fresh.ts", "sub/ignored.log")
	out := queryFiles(t, nil, &apppb.FindFiles{Cwd: dir})
	got := filePaths(out.GetFiles())
	slices.Sort(got)
	want := []string{".gitignore", "fresh.txt", "kept.log", "sub/Fresh.ts", "sub/Tracked.ts", "tracked.txt"}
	if out.GetPartial() || !slices.Equal(got, want) {
		t.Fatalf("files = %v, partial = %v", got, out.GetPartial())
	}
	out = queryFiles(t, nil, &apppb.FindFiles{Cwd: filepath.Join(dir, "sub")})
	if got := filePaths(out.GetFiles()); !slices.Equal(got, []string{"Fresh.ts", "Tracked.ts"}) || out.GetPartial() {
		t.Fatalf("subdirectory files = %v, partial = %v", got, out.GetPartial())
	}
	for _, limits := range []fileLimits{{bytes: 8 << 20, paths: 1}, {bytes: 4, paths: 50_000}} {
		partial, err := gitFiles(t.Context(), dir, limits, func(string) {})
		if err != nil || !partial {
			t.Fatalf("capped git listing: partial = %v, error = %v", partial, err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := gitFiles(ctx, dir, filesLimits, func(string) {}); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled git listing: %v", err)
	}
}

func TestFilesGitStreamLimitsAndPaths(t *testing.T) {
	for _, tt := range []struct {
		name    string
		input   string
		limits  fileLimits
		want    []string
		partial bool
	}{
		{"deduplicate", "a\x00b\x00a\x00", filesLimits, []string{"a", "b"}, false},
		{"paths", "a\x00b\x00c\x00", fileLimits{bytes: 100, paths: 2}, []string{"a", "b"}, true},
		{"bytes", "a\x00long\x00", fileLimits{bytes: 5, paths: 10}, []string{"a"}, true},
		{"exact bytes", "a\x00", fileLimits{bytes: 2, paths: 10}, []string{"a"}, true},
		{"unsafe", "/abs\x00../escape\x00a/../b\x00./x\x00a//b\x00\xff\x00safe/x\x00", filesLimits, []string{"safe/x"}, false},
		{"long", strings.Repeat("x", maxFilePath+100) + "\x00ok\x00", filesLimits, []string{"ok"}, false},
		{"max length", strings.Repeat("x", maxFilePath) + "\x00", filesLimits, []string{strings.Repeat("x", maxFilePath)}, false},
		{"unfinished", "ok\x00unfinished", filesLimits, []string{"ok"}, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var got []string
			partial, err := readGitFiles(t.Context(), strings.NewReader(tt.input), tt.limits, func(path string) { got = append(got, path) })
			if err != nil || partial != tt.partial || !slices.Equal(got, tt.want) {
				t.Fatalf("files = %v, partial = %v, error = %v", got, partial, err)
			}
		})
	}
}

func TestFilesWalkSkipsDirectoriesAndSymlinks(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, "a.txt", "src/b.txt")
	for _, skip := range []string{".git", "node_modules", ".hg", ".svn", "vendor", "dist", "build", ".venv", "target", "__pycache__"} {
		writeFiles(t, dir, skip+"/hidden.txt", "src/"+skip+"/hidden.txt")
	}
	outside := t.TempDir()
	writeFiles(t, outside, "outside.txt")
	for name, target := range map[string]string{"linked-dir": outside, "linked-file": filepath.Join(dir, "a.txt")} {
		if err := os.Symlink(target, filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	var got []string
	partial, err := walkFiles(t.Context(), os.DirFS(dir), dir, filesLimits, func(path string) { got = append(got, path) })
	if err != nil || partial || !slices.Equal(got, []string{"a.txt", "linked-file", "src/b.txt"}) {
		t.Fatalf("files = %v, partial = %v, error = %v", got, partial, err)
	}
}

func TestFilesWalkLimits(t *testing.T) {
	t.Run("depth", func(t *testing.T) {
		dir := t.TempDir()
		writeFiles(t, dir, "a/b/kept.txt", "a/b/c/hidden.txt")
		var got []string
		partial, err := walkFiles(t.Context(), os.DirFS(dir), dir, fileLimits{paths: 100, depth: 2}, func(path string) { got = append(got, path) })
		if err != nil || !partial || !slices.Equal(got, []string{"a/b/kept.txt"}) {
			t.Fatalf("files = %v, partial = %v, error = %v", got, partial, err)
		}
	})
	t.Run("count", func(t *testing.T) {
		dir := t.TempDir()
		writeFiles(t, dir, "a.txt", "b.txt", "c.txt")
		var got []string
		partial, err := walkFiles(t.Context(), os.DirFS(dir), dir, fileLimits{paths: 2, depth: 12}, func(path string) { got = append(got, path) })
		if err != nil || !partial || !slices.Equal(got, []string{"a.txt", "b.txt"}) {
			t.Fatalf("files = %v, partial = %v, error = %v", got, partial, err)
		}
	})
}

func TestFilesWalkCancellation(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, "a")
	for _, before := range []bool{true, false} {
		ctx, cancel := context.WithCancel(t.Context())
		if before {
			cancel()
		}
		_, err := walkFiles(ctx, os.DirFS(dir), dir, filesLimits, func(string) { cancel() })
		cancel()
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled before = %v: %v", before, err)
		}
	}
}

func TestFilesWalkSkipsUnreadableDirectory(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, "locked/hidden.txt", "visible.txt")
	locked := filepath.Join(dir, "locked")
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o700) })
	if _, err := os.ReadDir(locked); err == nil {
		t.Skip("directory permissions are not enforced")
	}
	var got []string
	partial, err := walkFiles(t.Context(), os.DirFS(dir), dir, filesLimits, func(path string) { got = append(got, path) })
	if err != nil || partial || !slices.Equal(got, []string{"visible.txt"}) {
		t.Fatalf("files = %v, partial = %v, error = %v", got, partial, err)
	}
}

func TestFilesFallback(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	dir := t.TempDir()
	writeFiles(t, dir, "found.txt", "node_modules/hidden.txt")
	out := queryFiles(t, nil, &apppb.FindFiles{Cwd: dir})
	if out.GetPartial() || !slices.Equal(filePaths(out.GetFiles()), []string{"found.txt"}) {
		t.Fatalf("files = %v", out)
	}
}

func TestFilesSessionAndRejections(t *testing.T) {
	f := newFixture(t)
	create(f)
	dir := f.session(sid).GetCwd()
	writeFiles(t, dir, "session.txt")
	out := queryFiles(t, f.app, &apppb.FindFiles{SessionId: sid, Cwd: "ignored"})
	if got := filePaths(out.GetFiles()); !slices.Equal(got, []string{"session.txt"}) {
		t.Fatalf("session files = %v", got)
	}
	for _, tt := range []struct {
		name string
		q    *apppb.FindFiles
		code string
	}{
		{"no directory", &apppb.FindFiles{}, "invalid"},
		{"relative", &apppb.FindFiles{Cwd: "relative"}, "invalid"},
		{"unclean", &apppb.FindFiles{Cwd: dir + "/../unclean"}, "invalid"},
		{"missing", &apppb.FindFiles{Cwd: filepath.Join(dir, "missing")}, "invalid"},
		{"file", &apppb.FindFiles{Cwd: filepath.Join(dir, "session.txt")}, "invalid"},
		{"unknown session", &apppb.FindFiles{SessionId: strings.Repeat("a", 32), Cwd: dir}, "not_found"},
		{"long text", &apppb.FindFiles{Cwd: dir, Text: strings.Repeat("x", 257)}, "invalid"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			args, err := proto.Marshal(tt.q)
			if err != nil {
				t.Fatal(err)
			}
			_, err = (filer{f.app}).Query(t.Context(), keywire.Peer{}, args)
			var rej *state.Rejection
			if !errors.As(err, &rej) || rej.Code != tt.code {
				t.Fatalf("error = %v, want %s", err, tt.code)
			}
		})
	}
	for _, args := range [][]byte{{0xff}, {0x1a, 0x01, 0xff}} {
		_, err := (filer{f.app}).Query(t.Context(), keywire.Peer{}, args)
		var rej *state.Rejection
		if !errors.As(err, &rej) || rej.Code != "invalid" {
			t.Fatalf("malformed or invalid UTF-8: %v", err)
		}
	}
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	args, _ := proto.Marshal(&apppb.FindFiles{SessionId: sid})
	_, err := (filer{f.app}).Query(t.Context(), keywire.Peer{}, args)
	var rej *state.Rejection
	if !errors.As(err, &rej) || rej.Code != "invalid" {
		t.Fatalf("removed session directory: %v", err)
	}
}

func TestFilesRanking(t *testing.T) {
	for _, tt := range []struct {
		name, text string
		paths      []string
		want       string
		highlight  []uint32
	}{
		{"camel case", "sv", []string{"save/very/deep/x", "src/SessionView.tsx"}, "src/SessionView.tsx", []uint32{4, 11}},
		{"basename", "sv", []string{"some/very/scattered/x", "components/SessionView.tsx"}, "components/SessionView.tsx", []uint32{11, 18}},
		{"best alignment", "sv", []string{"src/SaveView.tsx"}, "src/SaveView.tsx", []uint32{4, 8}},
		{"unicode", "ÜÄ", []string{"notes/über/Ärger.md"}, "notes/über/Ärger.md", []uint32{6, 11}},
		{"contiguous", "ses", []string{"s/e/s/x", "Session.tsx"}, "Session.tsx", []uint32{0, 1, 2}},
		{"shorter", "x", []string{"xlong.txt", "x.ts"}, "x.ts", []uint32{0}},
		{"lexical", "x", []string{"xb.ts", "xa.ts"}, "xa.ts", []uint32{0}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			rank := newFileRank(tt.text, 1)
			for _, path := range tt.paths {
				rank.add(path)
			}
			files := rank.files()
			if len(files) != 1 || files[0].GetPath() != tt.want || !slices.Equal(files[0].GetHighlight(), tt.highlight) {
				t.Fatalf("files = %v, want %s %v", files, tt.want, tt.highlight)
			}
		})
	}
	rank := newFileRank("zz", 50)
	rank.add("session.tsx")
	if len(rank.files()) != 0 {
		t.Fatal("nonmatching file retained")
	}
}

func TestFilesEmptyOrderAndLimit(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, "b.ts", "a.ts", "long.txt", "x/a", "x/deep/a")
	out := queryFiles(t, nil, &apppb.FindFiles{Cwd: dir, Limit: 4})
	if got := filePaths(out.GetFiles()); !slices.Equal(got, []string{"a.ts", "b.ts", "long.txt", "x/a"}) {
		t.Fatalf("empty order = %v", got)
	}
	for _, f := range out.GetFiles() {
		if len(f.GetHighlight()) != 0 {
			t.Fatalf("empty text highlighted: %v", f)
		}
	}
	for i := range 60 {
		writeFiles(t, dir, fmt.Sprintf("file%02d.txt", i))
	}
	for _, limit := range []uint32{0, 1, 7, 50, 51} {
		out := queryFiles(t, nil, &apppb.FindFiles{Cwd: dir, Text: "file", Limit: limit})
		want := int(limit)
		if want == 0 || want > 50 {
			want = 50
		}
		if len(out.GetFiles()) != want {
			t.Fatalf("limit %d: got %d files", limit, len(out.GetFiles()))
		}
	}
}

func TestFilesHeapMatchesFullRanking(t *testing.T) {
	paths := make([]string, 200)
	for i := range paths {
		paths[i] = fmt.Sprintf("src/group%d/SessionView%d.tsx", i%9, i)
	}
	for _, text := range []string{"", "sesvw", "sgs"} {
		all, top := newFileRank(text, len(paths)), newFileRank(text, 7)
		for _, path := range paths {
			all.add(path)
		}
		for i := len(paths) - 1; i >= 0; i-- {
			top.add(paths[i])
		}
		want := all.files()
		want = want[:min(7, len(want))]
		if got := top.files(); !reflect.DeepEqual(got, want) {
			t.Fatalf("%q: top = %v, want %v", text, got, want)
		}
	}
}

func BenchmarkFindFiles(b *testing.B) {
	paths := make([]string, 20_000)
	for i := range paths {
		paths[i] = fmt.Sprintf("src/module%02d/components/group%02d/SessionView%05d.%s", i%37, i%19, i, []string{"tsx", "go", "test.ts"}[i%3])
	}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		rank := newFileRank("sesvw", 50)
		for _, path := range paths {
			rank.add(path)
		}
		if got := rank.files(); len(got) != 50 {
			b.Fatalf("got %d files", len(got))
		}
	}
}
