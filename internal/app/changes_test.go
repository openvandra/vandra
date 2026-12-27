package app

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func changesRepo(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	dir := t.TempDir()
	filesGit(t, dir, "init", "-b", "main")
	write := func(name, text string) {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("kept.txt", "one\ntwo\nthree\n")
	write("moved.txt", strings.Repeat("a line that stays the same\n", 10))
	write(".gitignore", "*.log\n")
	filesGit(t, dir, "add", ".")
	filesGit(t, dir, "commit", "-m", "test: base")
	filesGit(t, dir, "checkout", "-b", "feature")
	write("committed.txt", "on the branch\n")
	filesGit(t, dir, "add", ".")
	filesGit(t, dir, "commit", "-m", "test: on the branch")
	// Uncommitted: an edit, a rename, a new file and an ignored one.
	write("kept.txt", "one\n2\nthree\nfour\n")
	if err := os.Mkdir(filepath.Join(dir, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	filesGit(t, dir, "mv", "moved.txt", "sub/renamed.txt")
	write("new.txt", "brand new\n")
	write("noise.log", "ignored\n")
	return dir
}

func changedPaths(c *apppb.Changes) string {
	var out []string
	for _, f := range c.GetFiles() {
		p := f.GetPath()
		if f.GetOldPath() != "" {
			p = f.GetOldPath() + "->" + p
		}
		out = append(out, p+" +"+itoa(f.GetAdded())+" -"+itoa(f.GetRemoved()))
	}
	return strings.Join(out, ", ")
}

func itoa(n int32) string { return strconv.Itoa(int(n)) }

func TestChangesListsWhatIsUncommittedNewFilesIncluded(t *testing.T) {
	dir := changesRepo(t)
	c, err := changeLister{}.changes(context.Background(), dir, apppb.ChangeScope_CHANGE_SCOPE_UNCOMMITTED, "")
	if err != nil {
		t.Fatal(err)
	}
	if !c.GetRepository() || c.GetBranch() != "feature" || c.GetBase() != "main" || c.GetAhead() != 1 || c.GetBehind() != 0 {
		t.Fatalf("repository %v, branch %q, base %q, ahead %d, behind %d", c.GetRepository(), c.GetBranch(), c.GetBase(), c.GetAhead(), c.GetBehind())
	}
	if got, want := changedPaths(c), "kept.txt +2 -1, new.txt +1 -0, moved.txt->sub/renamed.txt +0 -0"; got != want {
		t.Fatalf("files %s, want %s", got, want)
	}
	if !strings.Contains(c.GetDiff(), "+brand new") || strings.Contains(c.GetDiff(), "ignored") {
		t.Fatalf("diff:\n%s", c.GetDiff())
	}
	// The repository's own index is left as it was: the new file is not
	// in it.
	out, err := exec.Command("git", "-C", dir, "status", "--porcelain").Output()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), "?? new.txt") {
		t.Fatalf("status:\n%s", out)
	}
}

func TestChangesDetectsSameSizeEditAtIndexTime(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	dir := t.TempDir()
	filesGit(t, dir, "init", "-b", "main")
	// Simulate a filesystem where ctime cannot distinguish the two writes.
	filesGit(t, dir, "config", "--local", "core.trustctime", "false")
	stamp := time.Unix(1700000000, 0)
	path := filepath.Join(dir, "committed.txt")
	write := func(text string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, stamp, stamp); err != nil {
			t.Fatal(err)
		}
	}
	write("before\n")
	filesGit(t, dir, "add", "committed.txt")
	filesGit(t, dir, "commit", "-m", "test: base")
	if err := os.Chtimes(filepath.Join(dir, ".git", "index"), stamp, stamp); err != nil {
		t.Fatal(err)
	}
	write("latest\n")
	c, err := changeLister{}.changes(t.Context(), dir, apppb.ChangeScope_CHANGE_SCOPE_UNCOMMITTED, "committed.txt")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(c.GetDiff(), "+latest") {
		t.Fatalf("missing working tree edit: %s", c.GetDiff())
	}
}

func TestChangesOnABranchCountFromItsBase(t *testing.T) {
	dir := changesRepo(t)
	c, err := changeLister{}.changes(context.Background(), dir, apppb.ChangeScope_CHANGE_SCOPE_BRANCH, "")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := changedPaths(c), "committed.txt +1 -0, kept.txt +2 -1, new.txt +1 -0, moved.txt->sub/renamed.txt +0 -0"; got != want {
		t.Fatalf("files %s, want %s", got, want)
	}
	one, err := changeLister{}.changes(context.Background(), dir, apppb.ChangeScope_CHANGE_SCOPE_BRANCH, "committed.txt")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(one.GetDiff(), "+on the branch") || strings.Contains(one.GetDiff(), "kept.txt") {
		t.Fatalf("one file's diff:\n%s", one.GetDiff())
	}
}

func TestChangesOutsideARepositoryAreNone(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	c, err := changeLister{}.changes(context.Background(), t.TempDir(), apppb.ChangeScope_CHANGE_SCOPE_UNCOMMITTED, "")
	if err != nil || c.GetRepository() || len(c.GetFiles()) != 0 {
		t.Fatalf("%v, %v", c, err)
	}
}

func TestChangesAreAskedOnlyOfASessionsOwnRepository(t *testing.T) {
	f := newFixture(t)
	for _, q := range []*apppb.ListChanges{
		{SessionId: sid, Scope: apppb.ChangeScope_CHANGE_SCOPE_UNCOMMITTED, Path: "../outside"},
		{SessionId: sid, Scope: apppb.ChangeScope_CHANGE_SCOPE_UNCOMMITTED, Path: "/etc/passwd"},
		{SessionId: sid},
		{SessionId: "../x", Scope: apppb.ChangeScope_CHANGE_SCOPE_UNCOMMITTED},
	} {
		b, _ := proto.Marshal(q)
		if _, err := (changeLister{f.app}).Query(context.Background(), keywire.Peer{}, b); err == nil || !strings.Contains(err.Error(), "invalid") && !strings.Contains(err.Error(), "malformed") {
			t.Errorf("%v: %v", q, err)
		}
	}
	b, _ := proto.Marshal(&apppb.ListChanges{SessionId: sid, Scope: apppb.ChangeScope_CHANGE_SCOPE_UNCOMMITTED})
	if _, err := (changeLister{f.app}).Query(context.Background(), keywire.Peer{}, b); err == nil || !strings.Contains(err.Error(), "no such session") {
		t.Errorf("unknown session: %v", err)
	}
}
