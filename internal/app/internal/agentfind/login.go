package agentfind

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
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
	f.loginOnce.Do(func() { f.login = f.askShell(ctx) })
	return f.login
}

// askShell asks the user's shell, set up as an interactive login shell,
// for its search path. It runs in "/", so nothing there sets up a
// project's tools, and what it prints is only read for the path.
func (f *Finder) askShell(ctx context.Context) []string {
	if f.shell == "" || !filepath.IsAbs(f.shell) {
		return nil
	}
	script := "echo " + loginMark + "; printenv PATH; echo " + loginMark
	cmd := exec.Command(f.shell, "-i", "-l", "-c", script)
	cmd.Dir = "/"
	cmd.Env = append(os.Environ(), "TERM=dumb")
	out, err := bounded(ctx, cmd, false, f.loginTimeout, LoginOutput)
	if err != nil {
		return nil
	}
	parts := bytes.Split(out, []byte(loginMark))
	if len(parts) < 3 {
		return nil
	}
	return filepath.SplitList(strings.TrimSpace(string(parts[len(parts)-2])))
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
