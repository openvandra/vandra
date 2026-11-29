package agentfind

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

// system is how the platform names, finds and runs programs. Windows'
// rules are kept apart from its host so that they are exercised anywhere.
type system struct {
	windows bool
	// exts are PATHEXT's extensions, lower case, in order; Windows only.
	exts []string
}

func hostSystem() system {
	return system{windows: runtime.GOOS == "windows", exts: parseExts(os.Getenv("PATHEXT"))}
}

// parseExts reads PATHEXT, falling back to Windows' own default.
func parseExts(v string) []string {
	var out []string
	for _, e := range strings.Split(v, ";") {
		if e = strings.ToLower(strings.TrimSpace(e)); len(e) > 1 && strings.HasPrefix(e, ".") {
			out = append(out, e)
		}
	}
	if len(out) == 0 {
		out = []string{".com", ".exe", ".bat", ".cmd"}
	}
	return out
}

// key compares paths: Windows ignores case.
func (s system) key(path string) string {
	if s.windows {
		return strings.ToLower(filepath.Clean(path))
	}
	return filepath.Clean(path)
}

// fold is s as Windows compares it, ignoring case.
func (s system) fold(v string) string {
	if s.windows {
		return strings.ToLower(v)
	}
	return v
}

// under says whether path is within root.
func (s system) under(path, root string) bool {
	if root == "" {
		return false
	}
	return strings.HasPrefix(s.key(path), s.key(root)+string(filepath.Separator))
}

func (s system) ext(path string) string { return strings.ToLower(filepath.Ext(path)) }

// runsExt says whether Windows runs a file by its extension.
func (s system) runsExt(path string) bool {
	ext := s.ext(path)
	for _, e := range s.exts {
		if e == ext {
			return true
		}
	}
	return false
}

// inDir is the file in dir a name is run as, if there is one. Windows
// tries PATHEXT's extensions in order and never runs a file without one,
// such as the sh script npm writes beside its shims.
func (s system) inDir(dir, name string) (string, bool) {
	exists := func(p string) bool { _, err := os.Lstat(p); return err == nil }
	if !s.windows {
		p := filepath.Join(dir, name)
		return p, exists(p)
	}
	if s.runsExt(name) {
		p := filepath.Join(dir, name)
		return p, exists(p)
	}
	for _, e := range s.exts {
		if p := filepath.Join(dir, name+e); exists(p) {
			return p, true
		}
	}
	return "", false
}

// lookIn finds name in dirs as a search path would: the first available
// one, or else the first there at all.
func (s system) lookIn(dirs []string, name string) (string, Stamp) {
	var path string
	stamp := Stamp{Availability: apppb.AgentAvailability_AGENT_AVAILABILITY_MISSING}
	for _, d := range dirs {
		p, ok := s.inDir(d, name)
		if !ok {
			continue
		}
		st := s.stamp(p)
		if st.Availability == apppb.AgentAvailability_AGENT_AVAILABILITY_AVAILABLE {
			return p, st
		}
		if path == "" && st.Availability == apppb.AgentAvailability_AGENT_AVAILABILITY_INACCESSIBLE {
			path, stamp = p, st
		}
	}
	return path, stamp
}

// appAlias says whether path is one of Windows' app execution aliases: an
// empty reparse point under WindowsApps that runs a Store app. It can be
// run, but not followed or measured.
func (s system) appAlias(path string) bool {
	if !s.windows || !strings.EqualFold(filepath.Base(filepath.Dir(path)), "WindowsApps") {
		return false
	}
	info, err := os.Lstat(path)
	return err == nil && !info.IsDir()
}

// foreign says whether a directory belongs to another system: a WSL
// distro, which is a Node of its own, seen from Windows, or Windows seen
// from WSL. fnm's per-shell directories are skipped too: each is a
// shell's own temporary link to an installation searched by itself.
func (s system) foreign(dir string, wsl bool) bool {
	d := strings.ToLower(strings.ReplaceAll(dir, "/", `\`))
	if strings.Contains(d, `\fnm_multishells\`) {
		return true
	}
	if s.windows {
		return strings.HasPrefix(d, `\\wsl$\`) || strings.HasPrefix(d, `\\wsl.localhost\`)
	}
	if !wsl {
		return false
	}
	// /mnt/c and the like: Windows' drives, as WSL mounts them.
	return len(dir) >= 6 && strings.HasPrefix(dir, "/mnt/") && dir[5] >= 'a' && dir[5] <= 'z' && (len(dir) == 6 || dir[6] == '/')
}

// stampAlias stamps an app execution alias by its own time: what it runs
// is the Store's to know.
func stampAlias(path string) Stamp {
	info, err := os.Lstat(path)
	if err != nil {
		return failed(path, err)
	}
	return Stamp{
		Availability: apppb.AgentAvailability_AGENT_AVAILABILITY_AVAILABLE,
		Target:       path,
		Fingerprint:  fmt.Sprintf("%s alias %d", path, info.ModTime().UnixNano()),
	}
}

// LookIn finds name in dirs as a search path on this machine would: the
// first one available, or else the first there at all; empty if none is.
func LookIn(dirs []string, name string) string {
	path, _ := hostSystem().lookIn(dirs, name)
	return path
}
