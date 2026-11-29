package agentfind

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

// dir is a directory searched, and how it came to be.
type dir struct {
	path  string
	found apppb.AgentFound
}

// dirs gathers the directories to search, in order and without repeats,
// at most MaxDirs.
type dirs struct {
	f    *Finder
	list []dir
	seen map[string]bool
}

func (d *dirs) add(path string, found apppb.AgentFound) {
	if len(d.list) >= MaxDirs || path == "" || !d.f.abs(path) || d.f.foreign(path, d.f.wsl()) {
		return
	}
	key := d.f.key(path)
	if d.seen[key] {
		return
	}
	d.seen[key] = true
	d.list = append(d.list, dir{filepath.Clean(path), found})
}

func (d *dirs) paths() []string {
	out := make([]string, len(d.list))
	for i, e := range d.list {
		out[i] = e.path
	}
	return out
}

// abs says whether path is absolute, as the host and, for Windows, its
// drives and shares have it.
func (s system) abs(path string) bool {
	if filepath.IsAbs(path) {
		return true
	}
	if !s.windows {
		return false
	}
	return len(path) >= 3 && path[1] == ':' && (path[2] == '\\' || path[2] == '/') || strings.HasPrefix(path, `\\`)
}

// search gathers the directories searched for q: the Node's search path,
// the user's, then the directories known installers use.
func (f *Finder) search(ctx context.Context, q Query) *dirs {
	d := &dirs{f: f, seen: map[string]bool{}}
	for _, p := range filepath.SplitList(f.getenv("PATH")) {
		d.add(p, apppb.AgentFound_AGENT_FOUND_SERVICE_PATH)
	}
	for _, p := range f.loginDirs(ctx) {
		d.add(p, apppb.AgentFound_AGENT_FOUND_LOGIN_PATH)
	}
	known := apppb.AgentFound_AGENT_FOUND_KNOWN_DIRECTORY
	for _, p := range q.Dirs {
		d.add(p, known)
	}
	for _, p := range f.knownDirs(q.Names) {
		d.add(p, known)
	}
	if prefix := f.npmPrefix(ctx, d.paths()); prefix != "" {
		d.add(f.npmBin(prefix), known)
	}
	for _, p := range f.versionDirs() {
		d.add(p, known)
	}
	return d
}

// knownDirs are the directories, beyond search paths, that installers put
// programs in, most specific first.
func (f *Finder) knownDirs(names []string) []string {
	h := f.home
	if !f.windows {
		out := nonEmpty(join(h, ".local", "bin"))
		out = append(out, f.systemDirs...)
		return append(out, nonEmpty(
			join(h, ".linuxbrew", "bin"),
			join(f.bunHome(), "bin"),
			join(f.voltaHome(), "bin"),
			join(h, ".npm-global", "bin"),
		)...)
	}
	local, roaming, data := f.getenv("LOCALAPPDATA"), f.getenv("APPDATA"), f.getenv("ProgramData")
	scoop, scoopGlobal := f.getenv("SCOOP"), f.getenv("SCOOP_GLOBAL")
	if scoop == "" {
		scoop = join(h, "scoop")
	}
	if scoopGlobal == "" {
		scoopGlobal = join(data, "scoop")
	}
	choco := f.getenv("ChocolateyInstall")
	if choco == "" {
		choco = join(data, "chocolatey")
	}
	out := nonEmpty(
		// The vendors' own installers, such as Claude Code's.
		join(h, ".local", "bin"),
		join(roaming, "npm"),
		join(f.voltaHome(), "bin"),
		join(f.bunHome(), "bin"),
		join(local, "pnpm"),
		join(scoop, "shims"),
		join(scoopGlobal, "shims"),
		join(local, "Microsoft", "WinGet", "Links"),
		join(choco, "bin"),
		join(local, "Microsoft", "WindowsApps"),
		f.getenv("NVM_SYMLINK"),
	)
	for _, pf := range nonEmpty(f.getenv("ProgramFiles"), f.getenv("ProgramFiles(x86)")) {
		out = append(out, join(pf, "nodejs"))
	}
	for _, n := range names {
		n = strings.TrimSuffix(n, filepath.Ext(n))
		for _, root := range nonEmpty(join(local, "Programs"), f.getenv("ProgramFiles")) {
			out = append(out, join(root, n), join(root, n, "bin"))
		}
	}
	return append(out, f.wingetPackages(join(local, "Microsoft", "WinGet", "Packages"), names)...)
}

// wingetPackages are the folders of the packages winget installed whose
// id mentions one of names, as "Vendor.Agent_Microsoft.Winget.Source_…"
// does: one level, never deeper.
func (f *Finder) wingetPackages(root string, names []string) []string {
	if root == "" {
		return nil
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		id := strings.ToLower(e.Name())
		for _, n := range names {
			n = strings.ToLower(strings.TrimSuffix(n, filepath.Ext(n)))
			if n != "" && strings.Contains(id, n) {
				out = append(out, filepath.Join(root, e.Name()))
				break
			}
		}
		if len(out) >= MaxDirs {
			break
		}
	}
	return out
}

// versionDirs are the directories of the node versions fnm and nvm
// installed, where npm puts the programs of their global packages: the
// default first and then the newest, one level each, never deeper.
func (f *Finder) versionDirs() []string {
	var out []string
	for _, root := range f.fnmRoots() {
		if f.windows {
			out = append(out, join(root, "aliases", "default"))
			for _, v := range newestFirst(join(root, "node-versions")) {
				out = append(out, join(v, "installation"))
			}
			continue
		}
		out = append(out, join(root, "aliases", "default", "bin"))
		for _, v := range newestFirst(join(root, "node-versions")) {
			out = append(out, join(v, "installation", "bin"))
		}
	}
	if f.windows {
		return append(out, newestFirst(f.getenv("NVM_HOME"))...)
	}
	nvm := f.getenv("NVM_DIR")
	if nvm == "" {
		nvm = join(f.home, ".nvm")
	}
	for _, v := range newestFirst(join(nvm, "versions", "node")) {
		out = append(out, join(v, "bin"))
	}
	return out
}

func (f *Finder) fnmRoots() []string {
	if d := f.getenv("FNM_DIR"); d != "" {
		return []string{d}
	}
	if f.windows {
		return nonEmpty(join(f.getenv("APPDATA"), "fnm"), join(f.getenv("LOCALAPPDATA"), "fnm"))
	}
	data := f.getenv("XDG_DATA_HOME")
	if data == "" {
		data = join(f.home, ".local", "share")
	}
	return nonEmpty(join(data, "fnm"), join(f.home, "Library", "Application Support", "fnm"), join(f.home, ".fnm"))
}

func (f *Finder) bunHome() string {
	if d := f.getenv("BUN_INSTALL"); d != "" {
		return d
	}
	return join(f.home, ".bun")
}

func (f *Finder) voltaHome() string {
	if d := f.getenv("VOLTA_HOME"); d != "" {
		return d
	}
	if f.windows {
		return join(f.getenv("LOCALAPPDATA"), "Volta")
	}
	return join(f.home, ".volta")
}

// npmBin is where npm puts the programs of its global packages.
func (f *Finder) npmBin(prefix string) string {
	if f.windows {
		return prefix
	}
	return filepath.Join(prefix, "bin")
}

// newestFirst lists the version directories in root, such as "v22.1.0",
// newest first, at most MaxDirs.
func newestFirst(root string) []string {
	if root == "" {
		return nil
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() && strings.HasPrefix(e.Name(), "v") {
			names = append(names, e.Name())
		}
	}
	slices.SortFunc(names, func(a, b string) int { return compareVersions(b, a) })
	if len(names) > MaxDirs {
		names = names[:MaxDirs]
	}
	for i, n := range names {
		names[i] = filepath.Join(root, n)
	}
	return names
}

// compareVersions orders "v1.10.0" after "v1.9.2", number by number.
func compareVersions(a, b string) int {
	pa, pb := strings.Split(strings.TrimPrefix(a, "v"), "."), strings.Split(strings.TrimPrefix(b, "v"), ".")
	for i := 0; i < len(pa) && i < len(pb); i++ {
		if len(pa[i]) != len(pb[i]) {
			return len(pa[i]) - len(pb[i])
		}
		if c := strings.Compare(pa[i], pb[i]); c != 0 {
			return c
		}
	}
	return len(pa) - len(pb)
}

// join is filepath.Join, empty when its base is.
func join(base string, elem ...string) string {
	if base == "" {
		return ""
	}
	return filepath.Join(append([]string{base}, elem...)...)
}

func nonEmpty(paths ...string) []string {
	return slices.DeleteFunc(paths, func(p string) bool { return p == "" })
}
