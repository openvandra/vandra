package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"testing"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func queryDirs(a *App, q *apppb.ListDirectories) (*apppb.Directories, error) {
	args, err := proto.Marshal(q)
	if err != nil {
		return nil, err
	}
	b, err := (dirLister{a}).Query(context.Background(), keywire.Peer{}, args)
	if err != nil {
		return nil, err
	}
	out := &apppb.Directories{}
	return out, proto.Unmarshal(b, out)
}

func mustDirs(t *testing.T, a *App, q *apppb.ListDirectories) *apppb.Directories {
	t.Helper()
	out, err := queryDirs(a, q)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func dirNames(d *apppb.Directories) []string {
	var names []string
	for _, e := range d.GetDirs() {
		names = append(names, e.GetName())
	}
	return names
}

func mkdirs(t *testing.T, root string, names ...string) {
	t.Helper()
	for _, n := range names {
		if err := os.MkdirAll(filepath.Join(root, filepath.FromSlash(n)), 0o700); err != nil {
			t.Fatal(err)
		}
	}
}

func TestDirsListsSubdirectories(t *testing.T) {
	home := t.TempDir()
	root := realDir(t.TempDir())
	mkdirs(t, root, "beta", "Alpha", "gamma/.git", ".hidden", "worktree")
	writeFiles(t, root, "file.txt", ".dotfile", "worktree/.git")
	a := &App{Home: home}

	out := mustDirs(t, a, &apppb.ListDirectories{Path: root})
	if got, want := dirNames(out), []string{"Alpha", "beta", "gamma", "worktree"}; !slices.Equal(got, want) {
		t.Fatalf("dirs = %v, want %v", got, want)
	}
	repos := map[string]bool{}
	for _, e := range out.GetDirs() {
		repos[e.GetName()] = e.GetRepository()
	}
	if repos["Alpha"] || repos["beta"] || !repos["gamma"] || !repos["worktree"] {
		t.Fatalf("repository flags = %v", repos)
	}
	if out.GetPath() != root || out.GetParent() != filepath.Dir(root) || out.GetHome() != home || out.GetPartial() {
		t.Fatalf("listing = path %q parent %q home %q partial %v", out.GetPath(), out.GetParent(), out.GetHome(), out.GetPartial())
	}

	out = mustDirs(t, a, &apppb.ListDirectories{Path: root, Hidden: true})
	if got, want := dirNames(out), []string{".hidden", "Alpha", "beta", "gamma", "worktree"}; !slices.Equal(got, want) {
		t.Fatalf("hidden dirs = %v, want %v", got, want)
	}
}

func TestDirsFollowsLinksToDirectories(t *testing.T) {
	root := t.TempDir()
	target := t.TempDir()
	mkdirs(t, target, ".git")
	writeFiles(t, root, "file.txt")
	links := map[string]string{"to-dir": target, "to-file": filepath.Join(root, "file.txt"), "dangling": filepath.Join(root, "missing")}
	for name, to := range links {
		if err := os.Symlink(to, filepath.Join(root, name)); err != nil {
			t.Skipf("cannot make links: %v", err)
		}
	}
	out := mustDirs(t, &App{Home: root}, &apppb.ListDirectories{Path: root})
	if len(out.GetDirs()) != 1 || out.GetDirs()[0].GetName() != "to-dir" || !out.GetDirs()[0].GetRepository() {
		t.Fatalf("dirs = %v", out.GetDirs())
	}
}

func TestDirsStopsAtTheLimit(t *testing.T) {
	root := t.TempDir()
	for i := range 12 {
		mkdirs(t, root, "d"+strconv.Itoa(i))
	}
	writeFiles(t, root, "a.txt", "b.txt")
	defer func(old dirsLimits) { listLimits = old }(listLimits)

	listLimits = dirsLimits{dirs: 5, entries: 1000}
	out := mustDirs(t, &App{Home: root}, &apppb.ListDirectories{Path: root})
	if len(out.GetDirs()) != 5 || !out.GetPartial() {
		t.Fatalf("got %d dirs, partial %v", len(out.GetDirs()), out.GetPartial())
	}
	listLimits = dirsLimits{dirs: 12, entries: 1000}
	out = mustDirs(t, &App{Home: root}, &apppb.ListDirectories{Path: root})
	if len(out.GetDirs()) != 12 || out.GetPartial() {
		t.Fatalf("got %d dirs, partial %v", len(out.GetDirs()), out.GetPartial())
	}
	listLimits = dirsLimits{dirs: 100, entries: 3}
	out = mustDirs(t, &App{Home: root}, &apppb.ListDirectories{Path: root})
	if len(out.GetDirs()) > 3 || !out.GetPartial() {
		t.Fatalf("got %d dirs, partial %v", len(out.GetDirs()), out.GetPartial())
	}
}

func TestDirsDefaultsToHome(t *testing.T) {
	home := t.TempDir()
	mkdirs(t, home, "code")
	out := mustDirs(t, &App{Home: home}, &apppb.ListDirectories{})
	if out.GetPath() != realDir(home) || out.GetHome() != home || !slices.Equal(dirNames(out), []string{"code"}) {
		t.Fatalf("listing = %v", out)
	}
}

func TestDirsResolvesTheProjectPathThroughALink(t *testing.T) {
	root := t.TempDir()
	target := realDir(t.TempDir())
	link := filepath.Join(root, "orchard")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("cannot make links: %v", err)
	}
	out := mustDirs(t, &App{}, &apppb.ListDirectories{Path: link})
	if out.GetPath() != projectKey(link, false) || out.GetPath() != target || out.GetParent() != filepath.Dir(target) {
		t.Fatalf("resolved listing = %v", out)
	}
}

func TestDirsAtARootHasNoParent(t *testing.T) {
	root := "/"
	if runtime.GOOS == "windows" {
		root = filepath.VolumeName(os.TempDir()) + `\`
	}
	out := mustDirs(t, &App{Home: t.TempDir()}, &apppb.ListDirectories{Path: root})
	if out.GetPath() != root || out.GetParent() != "" {
		t.Fatalf("path %q parent %q", out.GetPath(), out.GetParent())
	}
}

func TestDirsRejectsBadPaths(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, "file.txt")
	a := &App{Home: root}
	for path, code := range map[string]string{
		"relative":                        "invalid",
		root + string(filepath.Separator): "invalid",
		filepath.Join(root, "x") + string(filepath.Separator) + "..": "invalid",
		filepath.Join(root, "missing"):                               "not_found",
		filepath.Join(root, "file.txt"):                              "not_found",
	} {
		var r *state.Rejection
		if _, err := queryDirs(a, &apppb.ListDirectories{Path: path}); !errors.As(err, &r) || r.Code != code {
			t.Errorf("dirs %q: got %v, want %s", path, err, code)
		}
	}
}
