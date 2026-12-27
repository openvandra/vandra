package app

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func guardFind(t *testing.T, ctx context.Context, a *App, dir string) ([]string, error) {
	t.Helper()
	args, err := proto.Marshal(&apppb.FindFiles{Cwd: dir})
	if err != nil {
		t.Fatal(err)
	}
	b, err := (filer{a}).Query(ctx, keywire.Peer{}, args)
	if err != nil {
		return nil, err
	}
	var out apppb.FoundFiles
	if err := proto.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	names := filePaths(out.GetFiles())
	slices.Sort(names)
	return names, nil
}

func eachFinder(t *testing.T, f func(t *testing.T, git bool)) {
	for _, git := range []bool{false, true} {
		t.Run(map[bool]string{false: "walk", true: "git"}[git], func(t *testing.T) { f(t, git) })
	}
}

// A repository's own configuration can place its files in a private
// directory.
func TestPathGuardFoundInAnotherWorkTree(t *testing.T) {
	a := guardApp(t, "")
	guardWrite(t, a.Home, ".ssh/id_example", "private fixture")
	work := filepath.Dir(guardWrite(t, a.Home, "work/readme", "ok"))
	filesGit(t, work, "init")
	filesGit(t, work, "config", "core.worktree", filepath.Join(a.Home, ".ssh"))
	got, err := guardFind(t, t.Context(), a, work)
	if err != nil || !slices.Equal(got, []string{"readme"}) {
		t.Errorf("found %v, %v", got, err)
	}
}

// swapContext changes something once the request comes to run a program.
type swapContext struct {
	context.Context
	swap func()
}

func (c swapContext) Done() <-chan struct{} { c.swap(); return c.Context.Done() }
func (c swapContext) Err() error            { c.swap(); return c.Context.Err() }

// The directory looked in is the one that was checked.
func TestPathGuardFoundDirectoryReplaced(t *testing.T) {
	eachFinder(t, func(t *testing.T, git bool) {
		a := guardApp(t, "")
		private := filepath.Dir(guardWrite(t, a.Home, ".ssh/id_example", "private fixture"))
		work := filepath.Dir(guardWrite(t, a.Home, "work/readme", "ok"))
		if git {
			filesGit(t, private, "init")
			filesGit(t, work, "init")
		}
		ctx := swapContext{t.Context(), sync.OnceFunc(func() {
			if err := os.Rename(work, work+"-old"); err != nil {
				t.Error(err)
			}
			if err := os.Symlink(private, work); err != nil {
				t.Error(err)
			}
		})}
		if got, err := guardFind(t, ctx, a, work); rejectionCode(err) != "forbidden" {
			t.Errorf("found %v, %v", got, err)
		}
	})
}

func TestPathGuardFoundLinks(t *testing.T) {
	eachFinder(t, func(t *testing.T, git bool) {
		a := guardApp(t, "")
		key := guardWrite(t, a.Home, ".ssh/id_example", "private fixture")
		readme := guardWrite(t, a.Home, "work/readme", "ok")
		work := filepath.Dir(readme)
		guardLink(t, key, filepath.Join(work, "to-key"))
		guardLink(t, filepath.Join(work, "to-key"), filepath.Join(work, "to-link"))
		guardLink(t, filepath.Join(a.Home, ".ssh", "missing"), filepath.Join(work, "to-missing"))
		guardLink(t, filepath.Dir(key), filepath.Join(work, "to-directory"))
		guardLink(t, readme, filepath.Join(work, "to-readme"))
		if git {
			filesGit(t, work, "init")
		}
		got, err := guardFind(t, t.Context(), a, work)
		if err != nil || !slices.Equal(got, []string{"readme", "to-readme"}) {
			t.Errorf("found %v, %v", got, err)
		}
	})
}

func TestPathGuardWorktreeQueries(t *testing.T) {
	a := guardApp(t, "")
	for _, dir := range []string{".ssh", "work"} {
		guardWrite(t, a.Home, dir+"/file", "fixture")
		filesGit(t, filepath.Join(a.Home, dir), "init", "-b", "example")
	}
	guardLink(t, filepath.Join(a.Home, ".ssh"), filepath.Join(a.Home, "alias"))
	for rel, want := range map[string]string{"work": "", "missing": "not_found", ".ssh": "forbidden", ".ssh/missing": "forbidden", "alias": "forbidden"} {
		path := filepath.Join(a.Home, rel)
		args, err := proto.Marshal(&apppb.ReadBranch{Path: path})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := (branchReader{a}).Query(t.Context(), keywire.Peer{}, args); rejectionCode(err) != want || want == "" && err != nil {
			t.Errorf("branch of %s: %v, want %q", rel, err, want)
		}
		if args, err = proto.Marshal(&apppb.ListWorktrees{Path: path}); err != nil {
			t.Fatal(err)
		}
		if _, err := (worktreeLister{a}).Query(t.Context(), keywire.Peer{}, args); rejectionCode(err) != want || want == "" && err != nil {
			t.Errorf("worktrees of %s: %v, want %q", rel, err, want)
		}
	}
}
