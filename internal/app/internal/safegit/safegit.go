// Package safegit runs git for the Node in directories it does not control.
// A repository's own configuration can name programs for git to run (hooks,
// filters, diff drivers, an fsmonitor, a pager); the Node must never run
// them. Every command gets the overrides below through GIT_CONFIG_COUNT,
// which, unlike -c, keeps a key whose subsection holds "=" intact.
package safegit

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"

	"github.com/Bowl42/vandra/internal/app/internal/hidden"
)

// ErrConditionalInclude refuses a write whose configuration could change
// while it runs: an includeIf on the branch or the git directory can turn
// true in a worktree being created.
var ErrConditionalInclude = errors.New("the repository's configuration includes files by branch or directory; the Node will not create worktrees in it")

// hookEvents are githooks(5)'s events. hook.<event>.enabled=false stops
// hooks defined in configuration (Git 2.50 and later) as well as hook
// scripts; older versions ignore the key, and core.hooksPath covers them.
var hookEvents = []string{
	"applypatch-msg", "pre-applypatch", "post-applypatch", "pre-commit", "pre-merge-commit",
	"prepare-commit-msg", "commit-msg", "post-commit", "pre-rebase", "post-checkout", "post-merge",
	"pre-push", "pre-receive", "update", "proc-receive", "post-receive", "post-update",
	"reference-transaction", "push-to-checkout", "pre-auto-gc", "post-rewrite", "sendemail-validate",
	"fsmonitor-watchman", "p4-changelist", "p4-prepare-changelist", "p4-post-changelist",
	"p4-pre-submit", "post-index-change",
}

// fixed are the overrides every command gets, whatever the repository says.
var fixed = func() [][2]string {
	kv := [][2]string{
		{"core.hooksPath", os.DevNull},
		{"core.fsmonitor", "false"},
		{"core.pager", "cat"},
		{"core.editor", "true"},
		{"sequence.editor", "true"},
		{"core.askPass", ""},
		{"core.sshCommand", ""},
		{"core.gitProxy", ""},
		{"core.alternateRefsCommand", ""},
		{"diff.external", ""},
		{"protocol.allow", "never"},
		{"protocol.ext.allow", "never"},
		{"submodule.recurse", "false"},
		{"gc.auto", "0"},
		{"maintenance.auto", "false"},
		{"gc.recentObjectsHook", ""},
		{"commit.gpgSign", "false"},
		{"tag.gpgSign", "false"},
		{"push.gpgSign", "false"},
		{"gpg.program", ""},
		{"gpg.ssh.program", ""},
		{"gpg.x509.program", ""},
		{"gpg.ssh.defaultKeyCommand", ""},
		{"credential.helper", ""},
		{"credential.interactive", "false"},
	}
	for _, e := range hookEvents {
		kv = append(kv, [2]string{"hook." + e + ".enabled", "false"})
	}
	return kv
}()

// driverKeys are, per section, the keys of a named driver that run a
// program, and what each is set to instead.
var driverKeys = map[string][][2]string{
	"filter":  {{"process", ""}, {"clean", "cat"}, {"smudge", "cat"}, {"required", "false"}},
	"diff":    {{"textconv", ""}, {"command", ""}},
	"merge":   {{"driver", ""}},
	"trailer": {{"cmd", ""}, {"command", ""}},
}

// maxDrivers bounds the named drivers one repository may define.
const maxDrivers = 512

// Repo is git for one directory, with that directory's drivers known.
type Repo struct {
	git, dir string
	env      []string
}

// Open finds the drivers dir's configuration defines, so that each
// command can disable them.
func Open(ctx context.Context, dir string) (*Repo, error) {
	git, err := Path()
	if err != nil {
		return nil, err
	}
	r := &Repo{git: git, dir: dir, env: environment(nil)}
	names, err := r.names(ctx, "--includes", `^(filter|diff|merge|trailer)\.`)
	if err != nil {
		return nil, err
	}
	var extra [][2]string
	seen := map[string]bool{}
	for _, name := range names {
		section, rest, ok := strings.Cut(name, ".")
		i := strings.LastIndexByte(rest, '.')
		if !ok || i < 0 {
			continue // no subsection: diff.external and such are fixed
		}
		sub := rest[:i]
		keys := driverKeys[section]
		if keys == nil || seen[section+"\x00"+sub] {
			continue
		}
		seen[section+"\x00"+sub] = true
		if len(seen) > maxDrivers {
			return nil, fmt.Errorf("the repository defines more than %d git drivers", maxDrivers)
		}
		for _, kv := range keys {
			extra = append(extra, [2]string{section + "." + sub + "." + kv[0], kv[1]})
		}
	}
	r.env = environment(extra)
	return r, nil
}

// WithIndex is r using index as its index file.
func (r *Repo) WithIndex(index string) *Repo {
	c := *r
	c.env = append(append([]string(nil), r.env...), "GIT_INDEX_FILE="+index)
	return &c
}

// Command is git with args in r's directory, the pager off.
func (r *Repo) Command(ctx context.Context, args ...string) *exec.Cmd {
	cmd := hidden.CommandContext(ctx, r.git, append([]string{"--no-pager", "-C", r.dir}, args...)...)
	cmd.Env = r.env
	return cmd
}

// CheckWrite refuses to change r's repository if the configuration it
// controls could include more once the change is under way. The user's
// own global configuration is theirs; includeIf by directory is common
// there.
func (r *Repo) CheckWrite(ctx context.Context) error {
	names, err := r.names(ctx, "--local", "--includes", `^includeif\.`)
	if err != nil {
		return err
	}
	// A worktree's own configuration file is read only with this extension.
	ext, err := r.Command(ctx, "config", "--local", "--type=bool", "--get", "extensions.worktreeConfig").Output()
	var exit *exec.ExitError
	if err != nil && (!errors.As(err, &exit) || exit.ExitCode() != 1) {
		return fmt.Errorf("git config: %w", err)
	}
	if strings.TrimSpace(string(ext)) == "true" {
		n, err := r.names(ctx, "--worktree", "--includes", `^includeif\.`)
		if err != nil {
			return err
		}
		names = append(names, n...)
	}
	for _, name := range names {
		rest := strings.TrimPrefix(name, "includeif.")
		cond := strings.ToLower(rest[:max(strings.LastIndexByte(rest, '.'), 0)])
		for _, p := range []string{"onbranch:", "gitdir:", "gitdir/i:"} {
			if strings.HasPrefix(cond, p) {
				return ErrConditionalInclude
			}
		}
	}
	return nil
}

// names lists the configuration keys matching pattern, exactly as git
// spells them, subsections included.
func (r *Repo) names(ctx context.Context, opts ...string) ([]string, error) {
	pattern := opts[len(opts)-1]
	args := append(append([]string{"config"}, opts[:len(opts)-1]...), "--null", "--name-only", "--get-regexp", pattern)
	cmd := r.Command(ctx, args...)
	var out, stderr bytes.Buffer
	stdout := &limited{b: &out, n: 1 << 20}
	cmd.Stdout, cmd.Stderr = stdout, &limited{b: &stderr, n: 4096}
	err := cmd.Run()
	if stdout.over {
		return nil, errors.New("git configuration exceeds the listing limit")
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 && stderr.Len() == 0 {
		return nil, nil // nothing matches
	}
	if err != nil {
		return nil, fmt.Errorf("git config: %w: %s", err, bytes.TrimSpace(stderr.Bytes()))
	}
	var names []string
	for _, n := range bytes.Split(out.Bytes(), []byte{0}) {
		if len(n) > 0 {
			names = append(names, string(n))
		}
	}
	return names, nil
}

// environment is the Node's environment without what would steer git or
// hand it credentials, plus the overrides.
func environment(extra [][2]string) []string {
	var env []string
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		switch u := strings.ToUpper(k); {
		case strings.HasPrefix(u, "GIT_"), u == "SSH_ASKPASS", u == "VANDRA_TOKEN":
			continue
		}
		env = append(env, kv)
	}
	env = append(env,
		"GIT_CONFIG_NOSYSTEM=1", "GIT_ATTR_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0",
		"GIT_OPTIONAL_LOCKS=0", "GIT_PAGER=cat", "GIT_EDITOR=true")
	all := append(append([][2]string(nil), fixed...), extra...)
	env = append(env, "GIT_CONFIG_COUNT="+strconv.Itoa(len(all)))
	for i, kv := range all {
		n := strconv.Itoa(i)
		env = append(env, "GIT_CONFIG_KEY_"+n+"="+kv[0], "GIT_CONFIG_VALUE_"+n+"="+kv[1])
	}
	return env
}

// limited keeps the first n bytes written, noting whether more came.
type limited struct {
	b    *bytes.Buffer
	n    int
	over bool
}

func (l *limited) Write(p []byte) (int, error) {
	room := l.n - l.b.Len()
	l.b.Write(p[:max(min(len(p), room), 0)])
	l.over = l.over || len(p) > room
	return len(p), nil
}
