// Package safegit runs git for the Node in directories it does not control.
// A repository's configuration can name programs for git to run (hooks,
// filters, diff drivers, transports, an fsmonitor, a pager); the Node must
// never run them.
//
// System and global configuration are not read at all: git sees an empty
// global file, and only the user's settings that cannot run anything are
// carried over. What is left, the repository's own configuration and what
// it includes, is overridden key by key through GIT_CONFIG_COUNT, which,
// unlike -c, keeps a key whose subsection holds "=" intact.
package safegit

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/openvandra/vandra/internal/app/internal/hidden"
)

// ErrConditionalInclude refuses a write whose configuration could change
// while it runs: an includeIf condition can turn true in a worktree being
// created.
var ErrConditionalInclude = errors.New("the repository's configuration includes files under conditions; the Node will not create worktrees in it")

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

// protocols are git's transports; protocol.<name>.allow outranks
// protocol.allow, so each is closed by name.
var protocols = []string{"file", "git", "ssh", "http", "https", "ext"}

// fixed are the overrides every command gets, whatever the repository says.
var fixed = func() [][2]string {
	kv := [][2]string{
		{"core.hooksPath", os.DevNull},
		{"core.fsmonitor", ""},
		{"core.pager", "cat"},
		{"core.editor", "true"},
		{"sequence.editor", "true"},
		{"core.askPass", ""},
		{"core.sshCommand", ""},
		{"core.gitProxy", ""},
		{"core.alternateRefsCommand", ""},
		{"diff.external", ""},
		{"diff.ignoreSubmodules", "all"},
		{"diff.submodule", "short"},
		{"status.submoduleSummary", "false"},
		{"submodule.recurse", "false"},
		{"fetch.recurseSubmodules", "false"},
		{"protocol.allow", "never"},
		{"gc.auto", "0"},
		{"maintenance.auto", "false"},
		{"gc.recentObjectsHook", ""},
		{"commit.gpgSign", "false"},
		{"tag.gpgSign", "false"},
		{"push.gpgSign", "false"},
		{"log.showSignature", "false"},
		{"gpg.program", ""},
		{"gpg.openpgp.program", ""},
		{"gpg.ssh.program", ""},
		{"gpg.x509.program", ""},
		{"gpg.ssh.defaultKeyCommand", ""},
		{"credential.helper", ""},
		{"credential.interactive", "false"},
	}
	for _, p := range protocols {
		kv = append(kv, [2]string{"protocol." + p + ".allow", "never"})
	}
	for _, e := range hookEvents {
		kv = append(kv, [2]string{"hook." + e + ".enabled", "false"})
	}
	return kv
}()

// named are, per section, the keys of a named subsection that run a
// program or reach another repository, and what each is set to instead.
// An empty filter command passes content through; an empty diff command
// makes git refuse rather than run anything.
var named = map[string][][2]string{
	"filter":    {{"process", ""}, {"clean", ""}, {"smudge", ""}, {"required", "false"}},
	"diff":      {{"textconv", ""}, {"command", ""}},
	"merge":     {{"driver", ""}},
	"trailer":   {{"cmd", ""}, {"command", ""}},
	"protocol":  {{"allow", "never"}},
	"remote":    {{"uploadpack", ""}, {"receivepack", ""}, {"vcs", ""}, {"promisor", "false"}},
	"submodule": {{"ignore", "all"}, {"update", "none"}, {"fetchRecurseSubmodules", "false"}},
}

// carried are the user's global settings kept for the Node's git. None
// can run a program; each changes what git reads, writes or trusts. They
// are passed with the overrides, which outrank the repository's own
// configuration, so one the repository sets is not carried; git reads
// safe.directory from no repository, so that is always carried, a "*" in
// it included, as the user's own git trusts what it names.
var carried = map[string]bool{
	"core.excludesfile": true, "core.autocrlf": true, "core.eol": true, "core.safecrlf": true,
	"core.longpaths": true, "core.precomposeunicode": true, "safe.directory": true,
}

// maxNamed bounds the named subsections one repository may define.
const maxNamed = 512

// Repo is git for one directory, with that directory's configuration known.
type Repo struct {
	git, dir string
	env      []string
}

// Open reads dir's configuration once: the subsections it names, to
// override, and the user's carried settings.
func Open(ctx context.Context, dir string) (*Repo, error) {
	git, err := Path()
	if err != nil {
		return nil, err
	}
	r := &Repo{git: git, dir: dir}
	sections := strings.Join(keys(named), "|")
	entries, err := r.config(ctx, base(true), "--includes", "--show-scope", "--null", "--get-regexp",
		`^(`+sections+`)\.|^(`+strings.ReplaceAll(strings.Join(keys(carried), "|"), ".", `\.`)+`)$`)
	if err != nil {
		return nil, err
	}
	var extra, global [][2]string
	seen, set := map[string]bool{}, map[string]bool{}
	for _, e := range entries {
		if e.scope == "global" {
			if carried[e.key] {
				value := e.value
				if e.implicit {
					value = "true" // a bare key is a true boolean
				}
				global = append(global, [2]string{e.key, value})
			}
			continue
		}
		if e.scope != "local" && e.scope != "worktree" {
			continue // system is never read; command is this package's own
		}
		set[e.key] = true
		section, rest, ok := strings.Cut(e.key, ".")
		i := strings.LastIndexByte(rest, '.')
		if !ok || i < 0 || named[section] == nil {
			continue
		}
		sub := section + "." + rest[:i]
		if seen[sub] {
			continue
		}
		seen[sub] = true
		if len(seen) > maxNamed {
			return nil, fmt.Errorf("the repository's configuration names more than %d subsections", maxNamed)
		}
		for _, kv := range named[section] {
			extra = append(extra, [2]string{sub + "." + kv[0], kv[1]})
		}
	}
	for _, kv := range global {
		if kv[0] == "safe.directory" || !set[kv[0]] {
			extra = append(extra, kv)
		}
	}
	r.env = withOverrides(base(false), extra)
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
// controls includes files under any condition other than one on its
// remotes' URLs, which a worktree being made cannot turn.
func (r *Repo) CheckWrite(ctx context.Context) error {
	scopes := [][]string{{"--local"}}
	// The worktree's own file, whether or not git reads it now.
	out, err := r.Command(ctx, "rev-parse", "--path-format=absolute", "--git-path", "config.worktree").Output()
	if err != nil {
		return fmt.Errorf("git rev-parse: %w", err)
	}
	if file := strings.TrimSpace(string(out)); file != "" {
		info, err := os.Stat(file)
		switch {
		case err == nil && !info.Mode().IsRegular():
			// git would wait on a pipe the repository put there.
			return errors.New("the repository's worktree configuration is not a regular file")
		case err == nil:
			scopes = append(scopes, []string{"--file", file})
		}
	}
	for _, scope := range scopes {
		entries, err := r.config(ctx, r.env, append(scope, "--includes", "--null", "--get-regexp", `^includeif\.`)...)
		if err != nil {
			return err
		}
		for _, e := range entries {
			rest := strings.TrimPrefix(e.key, "includeif.")
			cond := strings.ToLower(rest[:max(strings.LastIndexByte(rest, '.'), 0)])
			if !strings.HasPrefix(cond, "hasconfig:remote.*.url:") {
				return ErrConditionalInclude
			}
		}
	}
	return nil
}

// entry is one setting; implicit when the key stands alone, with no "=".
type entry struct {
	scope, key, value string
	implicit          bool
}

// config runs git config with env, parsing its NUL-separated output, with
// the scope first when asked for.
func (r *Repo) config(ctx context.Context, env []string, args ...string) ([]entry, error) {
	cmd := hidden.CommandContext(ctx, r.git, append([]string{"--no-pager", "-C", r.dir, "config"}, args...)...)
	cmd.Env = env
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
	scoped := false
	for _, a := range args {
		scoped = scoped || a == "--show-scope"
	}
	fields := bytes.Split(bytes.TrimSuffix(out.Bytes(), []byte{0}), []byte{0})
	var entries []entry
	for i := 0; i < len(fields); i++ {
		var e entry
		if scoped {
			if i+1 >= len(fields) {
				return nil, errors.New("git config printed a scope with no entry")
			}
			e.scope, i = string(fields[i]), i+1
		}
		k, v, found := bytes.Cut(fields[i], []byte{'\n'})
		e.key, e.value, e.implicit = string(k), string(v), !found
		entries = append(entries, e)
	}
	return entries, nil
}

// base is the Node's environment without what would steer git or hand it
// credentials. PATH keeps only absolute directories: git runs what
// configuration names through the shell, and a relative entry would find
// it in the repository. Unless global is set, git reads no system or
// global configuration at all.
func base(global bool) []string {
	var env []string
	for _, kv := range os.Environ() {
		k, v, _ := strings.Cut(kv, "=")
		switch u := strings.ToUpper(k); {
		case strings.HasPrefix(u, "GIT_"), u == "SSH_ASKPASS", u == "VANDRA_TOKEN":
			continue
		case u == "PATH":
			kv = k + "=" + absolute(v)
		}
		env = append(env, kv)
	}
	env = append(env,
		"GIT_CONFIG_NOSYSTEM=1", "GIT_ATTR_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0",
		"GIT_OPTIONAL_LOCKS=0", "GIT_PAGER=cat", "GIT_EDITOR=true",
		"GIT_NO_LAZY_FETCH=1", "GIT_PROTOCOL_FROM_USER=0")
	if !global {
		env = append(env, "GIT_CONFIG_GLOBAL="+os.DevNull)
	}
	return withOverrides(env, nil)
}

func absolute(list string) string {
	var keep []string
	for _, dir := range filepath.SplitList(list) {
		if filepath.IsAbs(dir) {
			keep = append(keep, dir)
		}
	}
	return strings.Join(keep, string(os.PathListSeparator))
}

// withOverrides sets the fixed overrides, then extra, as GIT_CONFIG_COUNT
// entries, replacing any already in env.
func withOverrides(env []string, extra [][2]string) []string {
	out := make([]string, 0, len(env)+2*(len(fixed)+len(extra))+1)
	for _, kv := range env {
		if !strings.HasPrefix(kv, "GIT_CONFIG_COUNT=") && !strings.HasPrefix(kv, "GIT_CONFIG_KEY_") && !strings.HasPrefix(kv, "GIT_CONFIG_VALUE_") {
			out = append(out, kv)
		}
	}
	all := append(append([][2]string(nil), fixed...), extra...)
	out = append(out, "GIT_CONFIG_COUNT="+strconv.Itoa(len(all)))
	for i, kv := range all {
		n := strconv.Itoa(i)
		out = append(out, "GIT_CONFIG_KEY_"+n+"="+kv[0], "GIT_CONFIG_VALUE_"+n+"="+kv[1])
	}
	return out
}

func keys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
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
