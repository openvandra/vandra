//go:build unix

package app

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// onPrivateDir has f called before a private directory is read.
func onPrivateDir(t *testing.T, f func(dir string) error) {
	original := openPrivateDir
	t.Cleanup(func() { openPrivateDir = original })
	openPrivateDir = func(dir string) (*os.File, error) {
		if err := f(dir); err != nil {
			return nil, err
		}
		return original(dir)
	}
}

func openLinked(ctx context.Context, a *App, path string) error {
	_, f, _, err := a.openReadable(ctx, path)
	if err == nil {
		_ = f.Close()
	}
	return err
}

// settleDirs lets the directories made so far be old enough to be known by
// their times.
func settleDirs() { time.Sleep(privateSettle + 100*time.Millisecond) }

const privateSettle = 2 * time.Second

// Moving a directory changes nothing of the files in it.
func TestPathGuardLinkedDirectoryMoved(t *testing.T) {
	a := guardApp(t, "")
	guardWrite(t, a.Home, ".ssh/deep/id_example", "private fixture")
	for _, name := range []string{"one", "two"} {
		guardHardLink(t, guardWrite(t, a.Home, "work/"+name, "ok"), filepath.Join(a.Home, "work", "of-"+name, "link"))
	}
	settleDirs()
	for name, to := range map[string]string{"one": ".ssh/moved", "two": ".ssh/deep/moved"} {
		file := filepath.Join(a.Home, "work", name)
		guardRead(t, a, file, "")
		if err := os.Rename(filepath.Join(a.Home, "work", "of-"+name), filepath.Join(a.Home, to)); err != nil {
			t.Fatal(err)
		}
		guardRead(t, a, file, "forbidden")
	}
}

// Files just installed do not each have the private directories read again.
func TestPathGuardLinksJustMade(t *testing.T) {
	a := guardApp(t, "")
	for i := range 5 {
		guardWrite(t, a.Home, ".ssh/"+strconv.Itoa(i)+"/id_example", "private fixture")
	}
	settleDirs()
	var reads atomic.Int32
	onPrivateDir(t, func(string) error { reads.Add(1); return nil })
	for i := range 10 {
		name := strconv.Itoa(i)
		stored := guardWrite(t, a.Home, "store/"+name, "ok")
		guardRead(t, a, guardHardLink(t, stored, filepath.Join(a.Home, "work", name)), "")
	}
	if n := reads.Load(); n != 6 {
		t.Errorf("read %d private directories for ten files, want each of the 6 once", n)
	}
}

// One request waiting on another's look goes when it is cancelled, and
// takes no other's answer with it.
func TestPathGuardLinksCancelled(t *testing.T) {
	for _, first := range []bool{false, true} {
		t.Run(map[bool]string{false: "waiting", true: "looking"}[first], func(t *testing.T) {
			a := guardApp(t, "")
			guardWrite(t, a.Home, ".ssh/id_example", "private fixture")
			linked := guardHardLink(t, guardWrite(t, a.Home, "store/file", "ok"), filepath.Join(a.Home, "work", "file"))
			began, release := make(chan struct{}), make(chan struct{})
			begin, let := sync.OnceFunc(func() { close(began) }), sync.OnceFunc(func() { close(release) })
			onPrivateDir(t, func(string) error { begin(); <-release; return nil })
			type asked struct {
				cancel context.CancelFunc
				done   chan error
			}
			ask := func() asked {
				ctx, cancel := context.WithCancel(t.Context())
				q := asked{cancel, make(chan error, 1)}
				go func() { q.done <- openLinked(ctx, a, linked) }()
				return q
			}
			looking := ask()
			<-began
			waiting := ask()
			time.Sleep(50 * time.Millisecond)
			gone, stays := waiting, looking
			if first {
				gone, stays = looking, waiting
			}
			defer stays.cancel()
			gone.cancel()
			select {
			case err := <-gone.done:
				if err == nil {
					t.Error("a cancelled request was answered")
				}
			case <-time.After(3 * time.Second):
				t.Error("a cancelled request went on waiting")
				let()
				if err := <-gone.done; err == nil {
					t.Error("a cancelled request was answered")
				}
			}
			let()
			if err := <-stays.done; err != nil {
				t.Errorf("the other request: %v", err)
			}
		})
	}
}

// Those who ask at once share a look.
func TestPathGuardLinksShared(t *testing.T) {
	a := guardApp(t, "")
	guardWrite(t, a.Home, ".ssh/id_example", "private fixture")
	linked := guardHardLink(t, guardWrite(t, a.Home, "store/file", "ok"), filepath.Join(a.Home, "work", "file"))
	var looks atomic.Int32
	release := make(chan struct{})
	onPrivateDir(t, func(dir string) error {
		if filepath.Base(dir) == ".ssh" {
			looks.Add(1)
		}
		<-release
		return nil
	})
	var all sync.WaitGroup
	for range 20 {
		all.Go(func() {
			if err := openLinked(t.Context(), a, linked); err != nil {
				t.Error(err)
			}
		})
	}
	time.Sleep(500 * time.Millisecond)
	close(release)
	all.Wait()
	// The one going on, and the next.
	if n := looks.Load(); n > 2 {
		t.Errorf("looked %d times for 20 requests at once", n)
	}
}

// A directory that fails to be read is not one without files.
func TestPathGuardLinksFailed(t *testing.T) {
	for _, failure := range []error{syscall.EIO, syscall.ELOOP, syscall.EMFILE} {
		t.Run(failure.Error(), func(t *testing.T) {
			a := guardApp(t, "")
			key := guardWrite(t, a.Home, ".ssh/deep/id_example", "private fixture")
			copied := guardHardLink(t, key, filepath.Join(a.Home, "work", "copy"))
			failing := true
			onPrivateDir(t, func(dir string) error {
				if failing && filepath.Base(dir) == "deep" {
					return &fs.PathError{Op: "open", Path: dir, Err: failure}
				}
				return nil
			})
			guardRead(t, a, copied, "forbidden")
			guardRead(t, a, guardWrite(t, a.Home, "work/single", "ok"), "")
			failing = false
			guardRead(t, a, copied, "forbidden")
			linked := guardHardLink(t, guardWrite(t, a.Home, "store/file", "ok"), filepath.Join(a.Home, "work", "file"))
			guardRead(t, a, linked, "")
		})
	}
}

// A file that becomes a private one while git reads it is not told of.
func TestPathGuardChangedFileReplaced(t *testing.T) {
	a := guardApp(t, "")
	f := newFixtureWith(t, func(g *gate) Agent { return g }, func(app *App) { app.Home, app.StateDir = a.Home, a.StateDir })
	key := guardWrite(t, a.Home, ".ssh/id_example", "private fixture\n")
	work := filepath.Join(a.Home, "work")
	file := guardWrite(t, work, "file", "before\n")
	filesGit(t, work, "init", "-b", "main")
	filesGit(t, work, "add", ".")
	filesGit(t, work, "commit", "-m", "test: base")
	guardWrite(t, work, "file", "after\n")
	guardHardLink(t, file, filepath.Join(a.Home, "store", "file"))
	f.must("session.create", &apppb.CreateSession{Id: sidA, Agent: "gate", Cwd: work})
	args, err := proto.Marshal(&apppb.ListChanges{SessionId: sidA, Scope: apppb.ChangeScope_CHANGE_SCOPE_UNCOMMITTED})
	if err != nil {
		t.Fatal(err)
	}
	// The look is between the names git gives and what it reads.
	swap := sync.OnceFunc(func() {
		if err := os.Remove(file); err != nil {
			t.Error(err)
		}
		if err := os.Link(key, file); err != nil {
			t.Error(err)
		}
	})
	onPrivateDir(t, func(string) error { swap(); return nil })
	b, err := (changeLister{f.app}).Query(t.Context(), keywire.Peer{Role: keywire.RoleMember}, args)
	if rejectionCode(err) != "forbidden" {
		var out apppb.Changes
		_ = proto.Unmarshal(b, &out)
		t.Errorf("changes: %v; private: %v", err, strings.Contains(out.GetDiff(), "private fixture"))
	}
}

// A private directory that is not the one looked at once it is opened does
// not pass for one without files.
func TestPathGuardLinksDirectoryChanged(t *testing.T) {
	rename := func(t *testing.T, from, to string) {
		if err := os.Rename(from, to); err != nil {
			t.Error(err)
		}
	}
	mkdir := func(t *testing.T, dir string) {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Error(err)
		}
	}
	link := func(t *testing.T, target, at string) {
		if err := os.Symlink(target, at); err != nil {
			t.Error(err)
		}
	}
	for _, tc := range []struct {
		name, dir string
		change    func(t *testing.T, home, dir string)
		want      string // of the file whose other name was in dir
	}{
		{"root-removed", ".ssh", func(t *testing.T, _, dir string) {
			if err := os.RemoveAll(dir); err != nil {
				t.Error(err)
			}
		}, "forbidden"},
		{"root-renamed", ".ssh", func(t *testing.T, home, dir string) { rename(t, dir, filepath.Join(home, "old")) }, "forbidden"},
		{"root-replaced", ".ssh", func(t *testing.T, home, dir string) {
			rename(t, dir, filepath.Join(home, "old"))
			mkdir(t, dir)
		}, "forbidden"},
		{"root-linked", ".ssh", func(t *testing.T, home, dir string) {
			rename(t, dir, filepath.Join(home, "old"))
			link(t, filepath.Join(home, "empty"), dir)
		}, "forbidden"},
		// What was in it is private nowhere then.
		{"child-removed", "deep", func(t *testing.T, _, dir string) {
			if err := os.RemoveAll(dir); err != nil {
				t.Error(err)
			}
		}, ""},
		{"child-renamed", "deep", func(t *testing.T, _, dir string) { rename(t, dir, dir+"-moved") }, "forbidden"},
		{"child-replaced", "deep", func(t *testing.T, _, dir string) {
			rename(t, dir, dir+"-moved")
			mkdir(t, dir)
		}, "forbidden"},
		{"child-linked", "deep", func(t *testing.T, home, dir string) {
			rename(t, dir, dir+"-moved")
			link(t, filepath.Join(home, "empty"), dir)
		}, "forbidden"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := guardApp(t, "")
			key := guardWrite(t, a.Home, ".ssh/deep/id_example", "private fixture")
			copied := guardHardLink(t, key, filepath.Join(a.Home, "work", "copy"))
			mkdir(t, filepath.Join(a.Home, "empty"))
			changed := false
			onPrivateDir(t, func(dir string) error {
				if !changed && filepath.Base(dir) == tc.dir {
					changed = true
					tc.change(t, a.Home, dir)
				}
				return nil
			})
			guardRead(t, a, copied, tc.want)
			if !changed {
				t.Error("nothing changed")
			}
		})
	}
}

// One that changes each time it is looked at refuses, but only so long.
func TestPathGuardLinksDirectoryChanging(t *testing.T) {
	a := guardApp(t, "")
	guardWrite(t, a.Home, ".ssh/deep/id_example", "private fixture")
	linked := guardHardLink(t, guardWrite(t, a.Home, "store/file", "ok"), filepath.Join(a.Home, "work", "file"))
	changes := 0
	onPrivateDir(t, func(dir string) error {
		if filepath.Base(dir) != "deep" || changes < 0 {
			return nil
		}
		changes++
		if err := os.Rename(dir, dir+strconv.Itoa(changes)); err != nil {
			return err
		}
		return os.Mkdir(dir, 0o700)
	})
	guardRead(t, a, linked, "forbidden")
	if changes == 0 || changes > 5 {
		t.Errorf("looked again %d times", changes)
	}
	changes = -1
	guardRead(t, a, linked, "")
}

// A file git did not name at first, but that becomes a private one before
// its diff is made, is in the diff all the same.
func TestPathGuardChangesListedAgain(t *testing.T) {
	a := guardApp(t, "")
	f := newFixtureWith(t, func(g *gate) Agent { return g }, func(app *App) { app.Home, app.StateDir = a.Home, a.StateDir })
	key := guardWrite(t, a.Home, ".ssh/id_example", "private fixture\n")
	work := filepath.Join(a.Home, "work")
	file, other := guardWrite(t, work, "file", "before\n"), guardWrite(t, work, "other", "ok\n")
	filesGit(t, work, "init", "-b", "main")
	filesGit(t, work, "add", ".")
	filesGit(t, work, "commit", "-m", "test: base")
	guardWrite(t, work, "file", "after\n")
	guardHardLink(t, file, filepath.Join(a.Home, "store", "file"))
	f.must("session.create", &apppb.CreateSession{Id: sidA, Agent: "gate", Cwd: work})
	args, err := proto.Marshal(&apppb.ListChanges{SessionId: sidA, Scope: apppb.ChangeScope_CHANGE_SCOPE_UNCOMMITTED})
	if err != nil {
		t.Fatal(err)
	}
	swap := sync.OnceFunc(func() {
		if err := os.Remove(other); err != nil {
			t.Error(err)
		}
		if err := os.Link(key, other); err != nil {
			t.Error(err)
		}
	})
	onPrivateDir(t, func(string) error { swap(); return nil })
	b, err := (changeLister{f.app}).Query(t.Context(), keywire.Peer{Role: keywire.RoleMember}, args)
	if rejectionCode(err) != "forbidden" {
		var out apppb.Changes
		_ = proto.Unmarshal(b, &out)
		t.Errorf("changes: %v; private: %v", err, strings.Contains(out.GetDiff(), "private fixture"))
	}
}
