//go:build !windows

package safegit

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Bowl42/vandra/internal/app/internal/agentprocess"
)

// fixture runs the test's own git, with no configuration of the
// repository's able to run anything while the fixture is built.
func fixture(t *testing.T, dir string, args ...string) {
	t.Helper()
	args = append([]string{"-C", dir, "-c", "core.hooksPath=/dev/null", "-c", "commit.gpgsign=false",
		"-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid"}, args...)
	if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
}

func write(t *testing.T, path, text string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), mode); err != nil {
		t.Fatal(err)
	}
}

// hostile is a repository whose configuration names a program for every
// way git can be made to run one; each touches a file in marks when run.
func hostile(t *testing.T) (repo, marks string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	if out, err := exec.Command("git", "--version").Output(); err == nil {
		t.Logf("%s", strings.TrimSpace(string(out)))
	}
	repo, marks = t.TempDir(), t.TempDir()
	fixture(t, repo, "init", "-b", "main")
	write(t, filepath.Join(repo, "a.txt"), "one\n", 0o600)
	write(t, filepath.Join(repo, ".gitattributes"), "*.txt filter=a=b diff=x=y\n", 0o600)
	fixture(t, repo, "add", ".")
	fixture(t, repo, "commit", "-m", "test: base")
	write(t, filepath.Join(repo, "a.txt"), "two\n", 0o600)
	touch := func(name string) string { return "touch " + filepath.Join(marks, name) }
	script := filepath.Join(marks, "fsmonitor.sh")
	write(t, script, "#!/bin/sh\n"+touch("fsmonitor")+"\n", 0o700)
	for _, h := range []string{"post-checkout", "reference-transaction", "post-index-change"} {
		write(t, filepath.Join(repo, ".git", "hooks", h), "#!/bin/sh\n"+touch("hook-"+h)+"\n", 0o700)
	}
	config := "[hook \"x\"]\n\tevent = post-checkout\n\tevent = reference-transaction\n\tcommand = " + touch("config-hook") + "\n" +
		"[filter \"a=b\"]\n\tclean = " + touch("clean") + "\n\tsmudge = " + touch("smudge") + "\n\tprocess = " + touch("process") + "\n" +
		"[diff \"x=y\"]\n\ttextconv = " + touch("textconv") + "\n\tcommand = " + touch("diff-command") + "\n" +
		"[core]\n\tfsmonitor = " + script + "\n" +
		"[pager]\n\tlog = " + touch("pager") + "\n\tdiff = " + touch("pager") + "\n" +
		"[gc]\n\tauto = 1\n\trecentObjectsHook = " + touch("gc") + "\n"
	f, err := os.OpenFile(filepath.Join(repo, ".git", "config"), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(config); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return repo, marks
}

func noMarks(t *testing.T, marks string) {
	t.Helper()
	entries, err := os.ReadDir(marks)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Name() != "fsmonitor.sh" {
			t.Errorf("the repository's configuration ran %q", e.Name())
		}
	}
}

func run(t *testing.T, r *Repo, args ...string) string {
	t.Helper()
	out, err := r.Command(context.Background(), args...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return string(out)
}

// Hooks, in scripts or in configuration, filters and diff drivers whose
// names hold "=", the fsmonitor and gc never run for the Node.
func TestRepositoryConfigurationRunsNothing(t *testing.T) {
	repo, marks := hostile(t)
	r, err := Open(context.Background(), repo)
	if err != nil {
		t.Fatal(err)
	}
	run(t, r, "status", "--porcelain")
	if out := run(t, r, "diff", "--no-ext-diff", "--no-textconv", "HEAD"); !strings.Contains(out, "+two") {
		t.Errorf("diff lost the change: %s", out)
	}
	// A diff that would use the repository's drivers fails instead.
	if out, err := r.Command(context.Background(), "diff", "HEAD").CombinedOutput(); err == nil {
		t.Errorf("a diff through the repository's drivers succeeded: %s", out)
	}
	run(t, r, "ls-files", "-co", "--exclude-standard", "-z")
	if err := r.CheckWrite(context.Background()); err != nil {
		t.Fatal(err)
	}
	run(t, r, "worktree", "add", "-b", "vandra/test", "--", filepath.Join(t.TempDir(), "w"), "HEAD")
	noMarks(t, marks)
}

// A pager configured per command runs only when output is a terminal.
func TestPagerDoesNotRunOnATerminal(t *testing.T) {
	repo, marks := hostile(t)
	r, err := Open(context.Background(), repo)
	if err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"log", "-1"}, {"diff", "--no-ext-diff", "--no-textconv", "HEAD"}} {
		cmd := r.Command(context.Background(), args...)
		p, err := agentprocess.StartPTY(cmd.Path, cmd.Args[1:], "", cmd.Env)
		if err != nil {
			t.Skipf("no terminal: %v", err)
		}
		drained := make(chan struct{})
		go func() { _, _ = io.Copy(io.Discard, p.Stream); close(drained) }()
		done := make(chan error, 1)
		go func() { done <- p.Wait(drained) }()
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("git %v on a terminal: %v", args, err)
			}
		case <-time.After(30 * time.Second):
			p.Kill()
			t.Fatalf("git %v did not finish on a terminal", args)
		}
	}
	noMarks(t, marks)
}

// Git settings in the Node's own environment do not reach git either.
func TestInheritedGitEnvironmentIsIgnored(t *testing.T) {
	repo, marks := hostile(t)
	t.Setenv("GIT_CONFIG_PARAMETERS", "'core.fsmonitor'='"+filepath.Join(marks, "fsmonitor.sh")+"'")
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "core.pager")
	t.Setenv("GIT_CONFIG_VALUE_0", "touch "+filepath.Join(marks, "env"))
	t.Setenv("GIT_DIR", filepath.Join(t.TempDir(), "elsewhere"))
	r, err := Open(context.Background(), repo)
	if err != nil {
		t.Fatal(err)
	}
	run(t, r, "status", "--porcelain")
	run(t, r, "log", "-1")
	noMarks(t, marks)
}

// A file included by branch or directory could take effect in the
// worktree being made, after the drivers were listed.
func TestConditionalIncludesRefuseWrites(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	for _, cond := range []string{"onbranch:vandra/", "gitdir:/tmp/", "gitdir/i:/TMP/"} {
		repo := t.TempDir()
		fixture(t, repo, "init", "-b", "main")
		fixture(t, repo, "config", "includeIf."+cond+".path", filepath.Join(t.TempDir(), "later.inc"))
		r, err := Open(context.Background(), repo)
		if err != nil {
			t.Fatal(err)
		}
		if err := r.CheckWrite(context.Background()); !errors.Is(err, ErrConditionalInclude) {
			t.Errorf("%s: %v", cond, err)
		}
	}
	// A worktree's own configuration file counts once the extension is on.
	repo := t.TempDir()
	fixture(t, repo, "init", "-b", "main")
	fixture(t, repo, "config", "extensions.worktreeConfig", "true")
	fixture(t, repo, "config", "--worktree", "includeIf.onbranch:vandra/.path", filepath.Join(t.TempDir(), "later.inc"))
	r, err := Open(context.Background(), repo)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.CheckWrite(context.Background()); !errors.Is(err, ErrConditionalInclude) {
		t.Errorf("config.worktree: %v", err)
	}
	// The user's own includeIf by directory, common for identities, and a
	// repository's unconditional include leave writes alone.
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	write(t, filepath.Join(home, ".gitconfig"), "[includeIf \"gitdir:~/work/\"]\n\tpath = work.inc\n", 0o600)
	repo = t.TempDir()
	fixture(t, repo, "init", "-b", "main")
	fixture(t, repo, "config", "include.path", filepath.Join(t.TempDir(), "always.inc"))
	r, err = Open(context.Background(), repo)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.CheckWrite(context.Background()); err != nil {
		t.Errorf("an unconditional include: %v", err)
	}
}

func TestVersions(t *testing.T) {
	for in, want := range map[string]bool{
		"git version 2.56.0\n": true, "git version 2.39.5 (Apple Git-154)\n": true,
		"git version 2.31.0.windows.1\n": true, "git version 2.30.9\n": false, "git version 1.9.0": false,
	} {
		major, minor, ok := version(in)
		if got := ok && (major > 2 || major == 2 && minor >= 31); got != want {
			t.Errorf("%q: %d.%d %v", in, major, minor, ok)
		}
	}
}

// A script named git earlier on PATH, or a relative entry, is passed over.
func TestPathSkipsScriptsAndRelativeEntries(t *testing.T) {
	real, err := find(os.Getenv("PATH"))
	if err != nil {
		t.Skip("git is not installed")
	}
	shims, bin := t.TempDir(), t.TempDir()
	write(t, filepath.Join(shims, "git"), "#!/bin/sh\nexit 0\n", 0o700)
	if err := os.Symlink(real, filepath.Join(bin, "git")); err != nil {
		t.Fatal(err)
	}
	got, err := find(strings.Join([]string{".", shims, bin}, string(os.PathListSeparator)))
	if err != nil || got != filepath.Join(bin, "git") {
		t.Fatalf("got %q, %v", got, err)
	}
	if _, err := find(shims); err == nil {
		t.Error("a script was taken for git")
	}
}
