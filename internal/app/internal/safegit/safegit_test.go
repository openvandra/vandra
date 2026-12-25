//go:build !windows

package safegit

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app/internal/agentprocess"
	"golang.org/x/sys/unix"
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
	write(t, filepath.Join(repo, "a.txt"), "two lines\n", 0o600)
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
	external := filepath.Join(marks, "external.sh")
	write(t, external, "#!/bin/sh\ntouch "+filepath.Join(marks, "external")+"\n", 0o700)
	t.Setenv("GIT_EXTERNAL_DIFF", external)
	write(t, filepath.Join(repo, ".gitattributes"), "*.txt filter=a=b diff=x=y\n# changed\n", 0o600)
	r, err := Open(context.Background(), repo)
	if err != nil {
		t.Fatal(err)
	}
	run(t, r, "status", "--porcelain")
	run(t, r, "log", "-1")
	// An inherited GIT_EXTERNAL_DIFF would outrank the configuration, which
	// makes a diff with no external program fail instead.
	if out, err := r.Command(context.Background(), "diff", "HEAD", "--", ".gitattributes").CombinedOutput(); err == nil {
		t.Errorf("a diff ran an external program: %s", out)
	}
	if err := os.Remove(external); err != nil {
		t.Fatal(err)
	}
	noMarks(t, marks)
}

// A file included by branch or directory could take effect in the
// worktree being made, after the drivers were listed.
func TestConditionalIncludesRefuseWrites(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	for _, cond := range []string{"onbranch:vandra/", "gitdir:/tmp/", "gitdir/i:/TMP/", "worktree:**/w/", "worktree/i:**/W/", "future:anything", "hasconfig:branch.*.merge:**"} {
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
	// A worktree's own configuration file counts once the extension is on,
	// even when an included file turns it on.
	repo := t.TempDir()
	fixture(t, repo, "init", "-b", "main")
	ext := filepath.Join(t.TempDir(), "ext.inc")
	write(t, ext, "[extensions]\n\tworktreeConfig = true\n", 0o600)
	fixture(t, repo, "config", "include.path", ext)
	write(t, filepath.Join(repo, ".git", "config.worktree"), "[includeIf \"onbranch:vandra/\"]\n\tpath = later.inc\n", 0o600)
	r, err := Open(context.Background(), repo)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.CheckWrite(context.Background()); !errors.Is(err, ErrConditionalInclude) {
		t.Errorf("config.worktree: %v", err)
	}
	// One that is a pipe is refused rather than waited on.
	if err := os.Remove(filepath.Join(repo, ".git", "config.worktree")); err != nil {
		t.Fatal(err)
	}
	if err := unix.Mkfifo(filepath.Join(repo, ".git", "config.worktree"), 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- r.CheckWrite(context.Background()) }()
	select {
	case err := <-done:
		if err == nil {
			t.Error("a pipe was taken for the worktree's configuration")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("checking a write waited on a pipe")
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
	fixture(t, repo, "config", "includeIf.hasconfig:remote.*.url:https://example.invalid/**.path", filepath.Join(t.TempDir(), "remote.inc"))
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
		"git version 2.32.0.windows.1\n": true, "git version 3.0.0\n": true,
		// 2.31 takes GIT_CONFIG_COUNT but reads the global file regardless.
		"git version 2.31.8\n": false, "git version 2.30.9\n": false, "git version 1.9.0": false,
		"git version x.y": false,
	} {
		if err := recent(in); (err == nil) != want {
			t.Errorf("%q: %v", in, err)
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
	if err != nil || got != real {
		t.Fatalf("got %q, %v", got, err)
	}
	if _, err := find(shims); err == nil {
		t.Error("a script was taken for git")
	}
}

// A partial clone's missing object is not fetched: that would run the
// repository's upload-pack command, which its own protocol setting
// outranking protocol.allow would otherwise let through.
func TestLazyFetchRunsNoTransport(t *testing.T) {
	_, marks := hostile(t)
	origin, repo := t.TempDir(), filepath.Join(t.TempDir(), "clone")
	fixture(t, origin, "init", "-b", "main")
	write(t, filepath.Join(origin, "big.txt"), "content\n", 0o600)
	fixture(t, origin, "add", ".")
	fixture(t, origin, "commit", "-m", "test: base")
	fixture(t, origin, "config", "uploadpack.allowFilter", "true")
	fixture(t, origin, "config", "uploadpack.allowAnySHA1InWant", "true")
	if out, err := exec.Command("git", "-c", "protocol.file.allow=always", "clone", "-q", "--filter=blob:none", "--no-checkout",
		"file://"+origin, repo).CombinedOutput(); err != nil {
		t.Fatalf("clone: %v: %s", err, out)
	}
	appendConfig(t, repo, "[remote \"origin\"]\n\tuploadpack = touch "+filepath.Join(marks, "uploadpack")+"; git-upload-pack\n"+
		"[protocol \"file\"]\n\tallow = always\n[protocol \"git\"]\n\tallow = always\n"+
		"[core]\n\tgitProxy = touch "+filepath.Join(marks, "gitproxy")+" #\n")
	r, err := Open(context.Background(), repo)
	if err != nil {
		t.Fatal(err)
	}
	if out, err := r.Command(context.Background(), "cat-file", "-p", "HEAD:big.txt").CombinedOutput(); err == nil {
		t.Errorf("a missing object was fetched: %s", out)
	}
	if out, err := r.Command(context.Background(), "worktree", "add", "-b", "w", "--", filepath.Join(t.TempDir(), "w"), "HEAD").CombinedOutput(); err == nil {
		t.Errorf("a worktree needing missing objects was made: %s", out)
	}
	noMarks(t, marks)
}

// A relative PATH entry would find a program the repository holds; the
// filter it names is never run either.
func TestRelativePathFindsNothingInTheRepository(t *testing.T) {
	repo, marks := hostile(t)
	write(t, filepath.Join(repo, "cat"), "#!/bin/sh\ntouch "+filepath.Join(marks, "relative-cat")+"\nexec /bin/cat\n", 0o700)
	appendConfig(t, repo, "[filter \"plain\"]\n\tclean = cat\n\tsmudge = cat\n")
	write(t, filepath.Join(repo, ".gitattributes"), "*.txt filter=plain\n", 0o600)
	t.Setenv("PATH", "."+string(os.PathListSeparator)+string(os.PathListSeparator)+os.Getenv("PATH")+string(os.PathListSeparator)+"bin")
	for _, kv := range base(false) {
		if path, ok := strings.CutPrefix(kv, "PATH="); ok {
			for _, dir := range filepath.SplitList(path) {
				if !filepath.IsAbs(dir) {
					t.Errorf("git is given the relative PATH entry %q", dir)
				}
			}
		}
	}
	r, err := Open(context.Background(), repo)
	if err != nil {
		t.Fatal(err)
	}
	run(t, r, "diff", "--no-ext-diff", "--no-textconv", "HEAD")
	run(t, r, "status", "--porcelain")
	noMarks(t, marks)
}

// Global configuration is not read: what it would run never runs, while
// the settings carried over (here an excludes file) still apply.
func TestGlobalConfigurationRunsNothing(t *testing.T) {
	repo, marks := hostile(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	write(t, filepath.Join(home, "ignore"), "*.log\n", 0o600)
	write(t, filepath.Join(home, ".gitconfig"), "[core]\n\texcludesFile = "+filepath.Join(home, "ignore")+"\n"+
		"\tfsmonitor = "+filepath.Join(marks, "fsmonitor.sh")+"\n\tpager = touch "+filepath.Join(marks, "global-pager")+"\n"+
		"[filter \"g\"]\n\tclean = touch "+filepath.Join(marks, "global-clean")+"\n"+
		"[diff]\n\tsubmodule = diff\n[protocol \"file\"]\n\tallow = always\n"+
		"[includeIf \"worktree:**/\"]\n\tpath = "+filepath.Join(home, "later.inc")+"\n", 0o600)
	write(t, filepath.Join(repo, ".gitattributes"), "*.txt filter=g\n", 0o600)
	write(t, filepath.Join(repo, "x.log"), "ignored\n", 0o600)
	r, err := Open(context.Background(), repo)
	if err != nil {
		t.Fatal(err)
	}
	if out := run(t, r, "ls-files", "-o", "--exclude-standard"); strings.Contains(out, "x.log") {
		t.Errorf("the user's excludes file was not carried over: %s", out)
	}
	run(t, r, "diff", "--no-ext-diff", "--no-textconv", "HEAD")
	if err := r.CheckWrite(context.Background()); err != nil {
		t.Errorf("the user's own includeIf: %v", err)
	}
	noMarks(t, marks)
}

// A configuration naming too many subsections to override is refused.
func TestTooManyNamedSubsectionsFail(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	repo := t.TempDir()
	fixture(t, repo, "init", "-b", "main")
	var b strings.Builder
	for i := range maxNamed + 1 {
		fmt.Fprintf(&b, "[filter \"f%d\"]\n\tclean = x\n", i)
	}
	appendConfig(t, repo, b.String())
	if _, err := Open(context.Background(), repo); err == nil {
		t.Error("opened a repository naming more subsections than can be overridden")
	}
}

// A pipe named git on PATH is passed over without waiting on it.
func TestFindDoesNotWaitOnAPipe(t *testing.T) {
	dir := t.TempDir()
	if err := unix.Mkfifo(filepath.Join(dir, "git"), 0o700); err != nil {
		t.Skip(err)
	}
	done := make(chan error, 1)
	go func() { _, err := find(dir); done <- err }()
	select {
	case err := <-done:
		if err == nil {
			t.Error("a pipe was taken for git")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("finding git waited on a pipe")
	}
}

// Every hook event the installed git documents is switched off.
func TestEveryDocumentedHookEventIsOff(t *testing.T) {
	out, err := exec.Command("man", "-P", "cat", "githooks").Output()
	if err != nil || len(out) == 0 {
		t.Skip("githooks(5) is not installed")
	}
	known := map[string]bool{}
	for _, e := range hookEvents {
		known[e] = true
	}
	in, documented := false, 0
	// Bold is printed by overstriking: a character, a backspace, again.
	plain := regexp.MustCompile(".\b").ReplaceAllString(string(out), "")
	for _, line := range strings.Split(plain, "\n") {
		trimmed := strings.TrimSpace(line)
		if line != "" && line[0] != ' ' && line[0] != '\t' {
			in = trimmed == "HOOKS"
			continue
		}
		if in && strings.HasPrefix(line, "   ") && !strings.HasPrefix(line, "    ") && trimmed != "" &&
			strings.Trim(trimmed, "abcdefghijklmnopqrstuvwxyz0123456789-") == "" {
			documented++
			if !known[trimmed] {
				t.Errorf("githooks(5) documents %q, which is not switched off", trimmed)
			}
		}
	}
	if documented == 0 {
		t.Error("no hook events were found in githooks(5); its layout has changed")
	}
}

func appendConfig(t *testing.T, repo, text string) {
	t.Helper()
	f, err := os.OpenFile(filepath.Join(repo, ".git", "config"), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(text); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

// A carried setting keeps its meaning: a bare key is true, and one the
// repository sets itself is the repository's.
func TestCarriedSettingsKeepTheirMeaning(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	write(t, filepath.Join(home, ".gitconfig"), "[core]\n\tautocrlf\n\teol = crlf\n", 0o600)
	repo := t.TempDir()
	fixture(t, repo, "init", "-b", "main")
	fixture(t, repo, "config", "core.eol", "lf")
	r, err := Open(context.Background(), repo)
	if err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{"core.autocrlf": "true", "core.eol": "lf"} {
		if got := strings.TrimSpace(run(t, r, "config", "--get", key)); got != want {
			t.Errorf("%s is %q, want %q", key, got, want)
		}
	}
}
