//go:build unix

package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// guardNotes is what is logged of the private paths from now on.
func guardNotes(t *testing.T) *[]string {
	notes, original := &[]string{}, logPrivatePathNote
	t.Cleanup(func() { logPrivatePathNote = original })
	logPrivatePathNote = func(what, path string, err error) {
		*notes = append(*notes, fmt.Sprintf("%s|%s|%v", what, path, err))
	}
	return notes
}

func withLinkLimits(t *testing.T, change func(*linkLimits)) {
	original := privateLinkLimits
	t.Cleanup(func() { privateLinkLimits = original })
	change(&privateLinkLimits)
}

// A private tree too large to look through does not let a file of several
// names be read; others are, and a listing still names it.
func TestPathGuardLinksUnknown(t *testing.T) {
	withLinkLimits(t, func(l *linkLimits) { l.entries = 2 })
	notes := guardNotes(t)
	a := guardApp(t, "")
	for i := range 5 {
		guardWrite(t, a.Home, fmt.Sprintf(".ssh/%d", i), "private fixture")
	}
	one := guardWrite(t, a.Home, "work/one", "ok")
	two := guardHardLink(t, one, filepath.Join(a.Home, "work", "two"))
	guardRead(t, a, two, "forbidden")
	guardRead(t, a, two, "forbidden")
	guardRead(t, a, guardWrite(t, a.Home, "work/single", "ok"), "")
	if n := len(guardRead(t, a, filepath.Dir(one), "").GetEntries()); n != 3 {
		t.Errorf("listed %d entries, want 3", n)
	}
	if len(*notes) != 1 || !strings.Contains((*notes)[0], "|"+filepath.Join(a.Home, ".ssh")+"|more than 2 entries") {
		t.Errorf("logged %q", *notes)
	}
}

// What was read before is used again, but not of a directory changed since.
func TestPathGuardLinksIndexed(t *testing.T) {
	withLinkLimits(t, func(l *linkLimits) { l.settle = 0 })
	a := guardApp(t, "")
	private := guardWrite(t, a.Home, ".ssh/deep/id_example", "private fixture")
	time.Sleep(50 * time.Millisecond) // a filesystem's clock is coarse
	one := guardWrite(t, a.Home, "work/one", "ok")
	look := func(path, want string, read int) {
		t.Helper()
		guardRead(t, a, path, want)
		if got := a.privateLinks.last.read; got != read {
			t.Errorf("read %d private directories for %s, want %d", got, filepath.Base(path), read)
		}
	}
	look(guardHardLink(t, one, filepath.Join(a.Home, "work", "two")), "", 2)
	look(one, "", 0)
	look(guardHardLink(t, private, filepath.Join(a.Home, "work", "copy")), "forbidden", 0)
	guardHardLink(t, one, filepath.Join(a.Home, ".ssh", "deep", "one"))
	look(one, "forbidden", 1)
	privateLinkLimits.kept = 0
	look(one, "forbidden", 2)
}

// A look that takes too long refuses, and says so; the next goes on from
// where it came to.
func TestPathGuardLinksTimeout(t *testing.T) {
	withLinkLimits(t, func(l *linkLimits) { l.wait, l.settle, l.again = 200*time.Millisecond, 0, 0 })
	notes := guardNotes(t)
	a := guardApp(t, "")
	guardWrite(t, a.Home, ".ssh/deep/id_example", "private fixture")
	time.Sleep(50 * time.Millisecond)
	linked := guardHardLink(t, guardWrite(t, a.Home, "store/file", "ok"), filepath.Join(a.Home, "work", "file"))
	release := make(chan struct{})
	held := true
	onPrivateDir(t, func(dir string) error {
		if held && filepath.Base(dir) == "deep" {
			<-release
		}
		return nil
	})
	guardRead(t, a, linked, "forbidden")
	time.Sleep(privateLinkLimits.wait)
	began := time.Now()
	guardRead(t, a, linked, "forbidden") // the look is held still
	if waited := time.Since(began); waited > privateLinkLimits.wait/2 {
		t.Errorf("waited %v on a look known to be held", waited)
	}
	a.privateLinks.mu.Lock()
	look := a.privateLinks.now
	a.privateLinks.mu.Unlock()
	close(release)
	<-look.done
	if len(*notes) != 1 || !strings.Contains((*notes)[0], "|"+filepath.Join(a.Home, ".ssh")+"|not done in 200ms") {
		t.Errorf("logged %q", *notes)
	}
	held = false
	privateLinkLimits.wait = 10 * time.Second
	guardRead(t, a, linked, "")
	if got := a.privateLinks.last.read; got != 1 {
		t.Errorf("read %d private directories, want the one not come to", got)
	}
}

// Where the system keeps a private directory from the Node, its files are
// protected by their names alone. Files elsewhere stay readable, those of
// several names too, and the log says once what is not protected.
func TestPathGuardUnseenDirectory(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root sees every directory")
	}
	for _, tc := range []struct{ name, rules, private, noted string }{
		{"directory", "", ".ssh/id_example", ".ssh"},
		{"path", `{"paths":["~/closed/key"]}`, "closed/key", "closed/key"},
		{"prefix", `{"prefixes":["~/closed/key-"]}`, "closed/key-1", "closed/key-*"},
	} {
		for _, mode := range []os.FileMode{0, 0o100} {
			t.Run(fmt.Sprintf("%s-%o", tc.name, mode), func(t *testing.T) {
				notes := guardNotes(t)
				a := guardApp(t, tc.rules)
				p := guardWrite(t, a.Home, tc.private, "private fixture")
				copied := guardHardLink(t, p, filepath.Join(a.Home, "work", "copy"))
				linked := guardHardLink(t, guardWrite(t, a.Home, "store/file", "ok"), filepath.Join(a.Home, "work", "file"))
				closed := filepath.Dir(p)
				if err := os.Chmod(closed, mode); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = os.Chmod(closed, 0o700) })
				for range 2 {
					guardRead(t, a, linked, "")
					guardRead(t, a, p, "forbidden")
				}
				// A rule that can be inspected in it still has its identity.
				known, wantNotes := tc.name == "path" && mode == 0o100, 1
				if known {
					wantNotes = 0
				}
				guardRead(t, a, copied, map[bool]string{false: "", true: "forbidden"}[known])
				if len(*notes) != wantNotes {
					t.Fatalf("logged %q", *notes)
				}
				if want := "|" + filepath.Join(a.Home, tc.noted) + "|"; !known && !strings.Contains((*notes)[0], want) {
					t.Errorf("logged %q, want %q", *notes, want)
				}
			})
		}
	}
}

func TestPathGuardBlockedOpen(t *testing.T) {
	a := guardApp(t, "")
	guardWrite(t, a.Home, ".ssh/id_example", "private fixture")
	file := guardWrite(t, a.Home, "work/file", "ok")
	f, err := os.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	filter := newPathFilter(t.Context(), a)
	if filter.blockedOpen(f, info) {
		t.Error("blocked an ordinary file")
	}
	if err := os.Rename(file, filepath.Join(a.Home, ".ssh", "file")); err != nil {
		t.Fatal(err)
	}
	if !filter.blockedOpen(f, info) {
		t.Error("a file moved to a private directory since it was opened is not blocked")
	}
	if err := os.Remove(filepath.Join(a.Home, ".ssh", "file")); err != nil {
		t.Fatal(err)
	}
	if !filter.blockedOpen(f, info) {
		t.Error("a file that is nowhere is not blocked")
	}
}

func TestPathGuardReferenceCancelled(t *testing.T) {
	a := guardApp(t, "")
	a.Uploads = t.TempDir()
	linked := guardHardLink(t, guardWrite(t, a.Home, "store/file", "ok"), filepath.Join(a.Home, "work", "file"))
	guardWrite(t, a.Home, ".ssh/id_example", "private fixture")
	f, err := os.Open(linked)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	id, err := a.up().refer(t.Context(), linked, f, info)
	if err != nil {
		t.Fatal(err)
	}
	release := make(chan struct{})
	onPrivateDir(t, func(string) error { <-release; return nil })
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	began := time.Now()
	if _, _, err := a.up().openRef(ctx, id); err == nil || time.Since(began) > 3*time.Second {
		t.Errorf("open after the request is gone: %v in %v", err, time.Since(began))
	}
	a.privateLinks.mu.Lock()
	look := a.privateLinks.now
	a.privateLinks.mu.Unlock()
	close(release)
	<-look.done
}

// Only whole files are taken from a listing that was cut.
func TestPathGuardChangesCut(t *testing.T) {
	whole := "1\t2\tone\x003\t4\t\x00old\x00new\x00-\t-\tlast\x00"
	for n := range len(whole) + 1 {
		files, cut := parseNumstat([]byte(whole[:n]))
		var got []string
		for _, f := range files {
			got = append(got, f.GetOldPath()+">"+f.GetPath())
		}
		want := []string{">one", "old>new", ">last"}
		ends := []int{8, 21, len(whole)}
		for len(want) > 0 && ends[len(want)-1] > n {
			want = want[:len(want)-1]
		}
		atEnd := n == 0 || n == ends[max(len(want), 1)-1]
		if strings.Join(got, " ") != strings.Join(want, " ") || cut == atEnd {
			t.Errorf("cut at %d: %q, %v", n, got, cut)
		}
	}
}
