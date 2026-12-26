package agentfind

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/openvandra/vandra/internal/app/internal/agentprocess"
)

// loginMark brackets the path in what the shell prints, apart from
// anything its startup files print.
const loginMark = "__vandra_login_path__"

// loginDirs is the search path the user has outside the Node, which a
// service started long ago or by a service manager lacks. On Windows it
// is the machine's and the user's, as the registry keeps them now, read
// every look; elsewhere the login shell's, asked once and remembered even
// when asking failed, so a shell that hangs is not asked every look.
func (f *Finder) loginDirs(ctx context.Context) []string {
	if f.windows {
		return f.registryDirs()
	}
	f.askOnce(ctx)
	return f.login
}

// askOnce asks the login shell once, remembering its answer even when
// asking failed, unless ctx ended first: the next look asks again.
func (f *Finder) askOnce(ctx context.Context) {
	f.loginMu.Lock()
	defer f.loginMu.Unlock()
	if f.loginAsked {
		return
	}
	login, env := f.askShell(ctx)
	if ctx.Err() != nil {
		return
	}
	f.login, f.loginEnv, f.loginAsked = login, env, true
}

// LoginDirs is the search path the user has outside the Node: the login
// shell's, or on Windows the registry's.
func (f *Finder) LoginDirs(ctx context.Context) []string { return f.loginDirs(ctx) }

// LoginEnv are the variables of names the login shell sets, asked once
// with its search path: the proxy a terminal of the user's reaches the
// internet through, which a service started by a service manager lacks.
// Nil on Windows, where a program's environment is already the user's.
func (f *Finder) LoginEnv(ctx context.Context) map[string]string {
	if f.windows {
		return nil
	}
	f.askOnce(ctx)
	return f.loginEnv
}

// LoginVars are the variables LoginEnv reads.
var LoginVars = []string{
	"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy",
	"ALL_PROXY", "all_proxy", "NO_PROXY", "no_proxy",
}

// askShell asks the user's shell, set up as an interactive login shell,
// for its search path and LoginVars, each printed between marks by
// printenv, which every shell runs alike. It runs in "/", so nothing
// there sets up a project's tools, and what it prints is only read for
// those.
func (f *Finder) askShell(ctx context.Context) ([]string, map[string]string) {
	if f.shell == "" || !filepath.IsAbs(f.shell) {
		return nil, nil
	}
	script := "echo " + loginMark + "; printenv PATH; echo " + loginMark
	for _, name := range LoginVars {
		script += "; printenv " + name + "; echo " + loginMark
	}
	cmd := exec.Command(f.shell, "-i", "-l", "-c", script)
	cmd.Dir = "/"
	cmd.Env = append(os.Environ(), "TERM=dumb")
	out, err := agentprocess.Bounded(ctx, cmd, false, f.loginTimeout, LoginOutput)
	if err != nil {
		return nil, nil
	}
	// What the startup files print comes before the first mark.
	parts := bytes.Split(out, []byte(loginMark))
	want := 1 + 1 + len(LoginVars) + 1
	if len(parts) < want {
		return nil, nil
	}
	parts = parts[len(parts)-want+1:]
	env := map[string]string{}
	for i, name := range LoginVars {
		if v := strings.TrimSpace(string(parts[1+i])); v != "" {
			env[name] = v
		}
	}
	return filepath.SplitList(strings.TrimSpace(string(parts[0]))), env
}

// regPath is a Path value from the registry.
type regPath struct {
	value string
	// expand says it is REG_EXPAND_SZ, naming variables as %NAME%.
	expand bool
}

// registryDirs are the machine's search path and then the user's, as a
// new logon would join them.
func (f *Finder) registryDirs() []string {
	if f.registry == nil {
		return nil
	}
	var dirs []string
	for _, v := range f.registry() {
		value := v.value
		if v.expand {
			value = expandWindows(value, f.getenv)
		}
		for _, d := range strings.Split(value, ";") {
			if d = strings.Trim(strings.TrimSpace(d), `"`); d != "" && !strings.Contains(d, "%") {
				dirs = append(dirs, d)
			}
		}
	}
	return dirs
}

// expandWindows replaces %NAME% with the variable's value, leaving names
// with no value as they are.
func expandWindows(s string, getenv func(string) string) string {
	var b strings.Builder
	for {
		i := strings.IndexByte(s, '%')
		if i < 0 {
			break
		}
		j := strings.IndexByte(s[i+1:], '%')
		if j < 0 {
			break
		}
		name := s[i+1 : i+1+j]
		b.WriteString(s[:i])
		if v := getenv(name); name != "" && v != "" {
			b.WriteString(v)
			s = s[i+2+j:]
			continue
		}
		b.WriteString("%" + name)
		s = s[i+1+j:]
	}
	b.WriteString(s)
	return b.String()
}
