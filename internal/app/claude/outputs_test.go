//go:build !windows

package claude

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/openvandra/vandra/internal/app"
)

// A background command's output is read from the session's own folder of
// tasks, within a bound; a file reached through a link, or named by what
// is no task's name, is not read.
func TestCommandOutputStaysInTheSessionsTasks(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("CLAUDE_CODE_TMPDIR", tmp)
	cwd, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a := &Agent{Projects: filepath.Join(t.TempDir(), "projects")}
	s := app.SessionRef{Cwd: cwd, Native: "1b6f0c2e-0000-4000-8000-000000000001"}
	root, _ := filepath.EvalSymlinks(filepath.Join(tmp))
	project := filepath.Join(root, "claude-"+strconv.Itoa(os.Getuid()), projectFolder(cwd))
	tasks := filepath.Join(project, s.Native, "tasks")
	if err := os.MkdirAll(tasks, 0o700); err != nil {
		t.Fatal(err)
	}
	big := strings.Repeat("x", maxOutputRead+10)
	if err := os.WriteFile(filepath.Join(tasks, "bok.output"), []byte(big), 0o600); err != nil {
		t.Fatal(err)
	}
	p, ok, err := a.CommandOutput(t.Context(), s, "bok", -1, 1<<30)
	if err != nil || !ok || len(p.Data) != maxOutputRead || p.At != 10 || p.Size != int64(len(big)) {
		t.Fatalf("read %d bytes at %d of %d, ok %v, %v", len(p.Data), p.At, p.Size, ok, err)
	}
	if p, ok, _ := a.CommandOutput(t.Context(), s, "bok", 5, 3); !ok || string(p.Data) != "xxx" || p.At != 5 {
		t.Fatalf("read %q at %d", p.Data, p.At)
	}

	secret := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(secret, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, filepath.Join(tasks, "blink.output")); err != nil {
		t.Fatal(err)
	}
	// Another session's folder of tasks, linked to a folder elsewhere.
	other := app.SessionRef{Cwd: cwd, Native: "1b6f0c2e-0000-4000-8000-000000000002"}
	if err := os.MkdirAll(filepath.Join(project, other.Native), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Dir(secret), filepath.Join(project, other.Native, "tasks")); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(secret, filepath.Join(filepath.Dir(secret), "bdir.output")); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		s    app.SessionRef
		task string
	}{
		{s, "blink"},
		{other, "bdir"},
		{s, "../" + other.Native + "/tasks/bok"},
		{app.SessionRef{Cwd: cwd, Native: "../" + s.Native}, "bok"},
	} {
		if p, ok, _ := a.CommandOutput(t.Context(), c.s, c.task, -1, 1024); ok || len(p.Data) > 0 {
			t.Fatalf("%s of %s read %q", c.task, c.s.Native, p.Data)
		}
	}
}
