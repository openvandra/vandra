package app_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func manageGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
}

func manageRepo(t *testing.T) (string, string) {
	t.Helper()
	top := t.TempDir()
	cwd := filepath.Join(top, "shared")
	must(t, os.Mkdir(cwd, 0o700))
	must(t, os.WriteFile(filepath.Join(cwd, "visible.txt"), []byte("before\n"), 0o600))
	must(t, os.WriteFile(filepath.Join(top, "private.txt"), []byte("private before\n"), 0o600))
	manageGit(t, top, "init", "-b", "main")
	manageGit(t, top, "config", "user.name", "Synthetic fixture")
	manageGit(t, top, "config", "user.email", "fixture@example.invalid")
	manageGit(t, top, "add", ".")
	manageGit(t, top, "commit", "-m", "test: synthetic base")
	must(t, os.WriteFile(filepath.Join(cwd, "visible.txt"), []byte("visible change\n"), 0o600))
	must(t, os.WriteFile(filepath.Join(cwd, "new.txt"), []byte("new shared file\n"), 0o600))
	must(t, os.WriteFile(filepath.Join(top, "private.txt"), []byte("private change\n"), 0o600))
	return top, cwd
}

func TestManageQueriesStayInsideSessionDirectory(t *testing.T) {
	f, p := managed(t)
	_, cwd := manageRepo(t)
	s := &apppb.Session{}
	must(t, f.Get(f.ctx, "sessions", sessionID, s))
	s.Cwd = cwd
	must(t, f.Put(f.ctx, "sessions", sessionID, s))
	_, err := f.query(p, "file.find", &apppb.FindFiles{SessionId: otherSessionID})
	refused(t, "forbidden", err)
	data, err := f.query(p, "file.find", &apppb.FindFiles{SessionId: sessionID})
	must(t, err)
	files := &apppb.FoundFiles{}
	must(t, proto.Unmarshal(data, files))
	if len(files.GetFiles()) != 2 {
		t.Fatalf("files: %v", files)
	}
	for _, file := range files.GetFiles() {
		if file.GetPath() != "visible.txt" && file.GetPath() != "new.txt" {
			t.Fatalf("foreign file: %s", file.GetPath())
		}
	}
	for _, path := range []string{"", "shared/visible.txt"} {
		data, err := f.query(p, "git.changes", &apppb.ListChanges{SessionId: sessionID, Scope: apppb.ChangeScope_CHANGE_SCOPE_UNCOMMITTED, Path: path})
		must(t, err)
		changes := &apppb.Changes{}
		must(t, proto.Unmarshal(data, changes))
		if !changes.GetRepository() || len(changes.GetFiles()) == 0 {
			t.Fatalf("changes: %v", changes)
		}
		if strings.Contains(changes.GetDiff(), "private change") || strings.Contains(changes.GetDiff(), "private.txt") {
			t.Fatal("changes exposed a sibling of cwd")
		}
		for _, file := range changes.GetFiles() {
			if !strings.HasPrefix(file.GetPath(), "shared/") {
				t.Fatalf("foreign change: %v", file)
			}
		}
	}
	must(t, os.Symlink("visible.txt", filepath.Join(cwd, "inside-link")))
	_, err = f.query(p, "file.find", &apppb.FindFiles{Text: "inside-link"})
	must(t, err)
}

func TestManageQueriesRefuseLexicalAndSymlinkEscapes(t *testing.T) {
	f, p := managed(t)
	top, cwd := manageRepo(t)
	s := &apppb.Session{}
	must(t, f.Get(f.ctx, "sessions", sessionID, s))
	s.Cwd = cwd
	must(t, f.Put(f.ctx, "sessions", sessionID, s))
	must(t, os.Symlink(top, filepath.Join(cwd, "escape")))
	must(t, os.Symlink(filepath.Join(top, "private.txt"), filepath.Join(cwd, "out.txt")))
	for _, path := range []string{"../private.txt", "sub/../../private.txt", filepath.Join(top, "private.txt"), "escape/private.txt", "escape/missing.txt", "out.txt"} {
		for _, q := range []*apppb.FindFiles{{Cwd: path}, {Text: path}} {
			_, err := f.query(p, "file.find", q)
			refused(t, "forbidden", err)
		}
		_, err := f.query(p, "git.changes", &apppb.ListChanges{Scope: apppb.ChangeScope_CHANGE_SCOPE_UNCOMMITTED, Path: path})
		refused(t, "forbidden", err)
		if !filepath.IsAbs(path) && !strings.Contains(path, "..") {
			_, err := f.query(p, "git.changes", &apppb.ListChanges{Scope: apppb.ChangeScope_CHANGE_SCOPE_UNCOMMITTED, Path: "shared/" + path})
			refused(t, "forbidden", err)
		}
	}
	// Results are checked too: a broad query cannot reveal an escaping link.
	_, err := f.query(p, "file.find", &apppb.FindFiles{})
	refused(t, "forbidden", err)
	_, err = f.query(p, "git.changes", &apppb.ListChanges{Scope: apppb.ChangeScope_CHANGE_SCOPE_UNCOMMITTED})
	refused(t, "forbidden", err)
	_, err = f.query(p, "git.changes", &apppb.ListChanges{Scope: apppb.ChangeScope_CHANGE_SCOPE_UNCOMMITTED, Path: "shared/visible.txt"})
	must(t, err)
}
