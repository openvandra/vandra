package agentcatalog

import (
	"maps"
	"net/url"
	"slices"
	"strings"
	"testing"
)

// Every argv the catalog runs is plain words for exec: nothing a shell
// would read, nothing that elevates, and every variable known.
func TestRecipesRunNothingThroughAShellOrElevated(t *testing.T) {
	elevating := map[string]bool{"sudo": true, "doas": true, "su": true, "runas": true, "pkexec": true, "gsudo": true}
	for _, goos := range []string{"darwin", "linux", "windows"} {
		for _, r := range For(goos) {
			if len(r.Methods) == 0 {
				t.Errorf("%s has no method on %s", r.ID, goos)
			}
			if len(r.Names) == 0 || len(r.Version) == 0 || !strings.HasPrefix(r.Homepage, "https://") {
				t.Errorf("%s is incomplete", r.ID)
			}
			for _, m := range r.Methods {
				for _, src := range append([]Source{m.Latest}, slices.Collect(maps.Values(m.Channels))...) {
					if !strings.HasPrefix(src.URL, "https://") {
						t.Errorf("%s %v: latest source %q is not https", r.ID, m.Method, src.URL)
					}
				}
				for _, q := range m.Requires {
					if _, ok := ParseVersionString(q.Min); q.Min != "" && !ok {
						t.Errorf("%s %v: minimum %q", r.ID, m.Method, q.Min)
					}
				}
				if m.Script != "" {
					u, err := url.Parse(m.Script)
					if err != nil || u.Scheme != "https" || !slices.Contains(m.ScriptHosts, u.Hostname()) {
						t.Errorf("%s %v: installer %q is not on its https hosts", r.ID, m.Method, m.Script)
					}
				}
				if (m.UserPrefix == "") != (len(m.PrefixArgs) == 0) {
					t.Errorf("%s %v: a user prefix needs its args, and only it", r.ID, m.Method)
				}
				for _, argv := range [][]string{m.Install, m.Update, m.PrefixArgs, m.VersionArgs} {
					for i, arg := range argv {
						if strings.ContainsAny(arg, "|&;<>()$`\\\"'*?[]#~!\n") || (i == 0 && elevating[strings.ToLower(arg)]) {
							t.Errorf("%s %v: argv %q", r.ID, m.Method, argv)
						}
					}
					if len(argv) == 0 {
						continue
					}
					v := Vars{Package: m.Package, Version: "1.2.3", Prefix: "/p", Script: "/tmp/x/install", Program: "/opt/agent"}
					if _, err := Expand(argv, v); err != nil {
						t.Errorf("%s %v: %v", r.ID, m.Method, err)
					}
				}
				for _, kv := range m.Env {
					if name, _, ok := strings.Cut(kv, "="); !ok || name == "" || strings.ContainsAny(name, "\n ") {
						t.Errorf("%s %v: env %q", r.ID, m.Method, kv)
					}
				}
				if len(m.Install) == 0 {
					t.Errorf("%s %v: no install argv", r.ID, m.Method)
				}
			}
		}
	}
}

func TestInstallArgvAddsPrefixArgsOnlyForAPrefix(t *testing.T) {
	m := npmMethod("@scope/agent", unix, "~/.local", needNPM)
	v := Vars{Package: m.Package, Version: "1.2.3"}
	got, _ := m.InstallArgv(v)
	if strings.Join(got, " ") != "npm install --global @scope/agent@1.2.3" {
		t.Fatalf("got %q", got)
	}
	v.Prefix = "/home/u/.local"
	got, _ = m.InstallArgv(v)
	if strings.Join(got, " ") != "npm install --global @scope/agent@1.2.3 --prefix /home/u/.local" {
		t.Fatalf("got %q", got)
	}
	// A value is never read for variables.
	v.Package = "{version}"
	if got, _ = m.InstallArgv(v); got[3] != "{version}@1.2.3" {
		t.Fatalf("got %q", got)
	}
	// An update names its installation's prefix; without one it fails
	// rather than updating whatever npm would choose.
	if _, err := m.UpdateArgv(Vars{Package: "a", Version: "1"}); err == nil {
		t.Fatal("updated without a prefix")
	}
	if _, err := brewMethod("agent").InstallArgv(Vars{Package: "agent", Prefix: "/p"}); err == nil {
		t.Fatal("installed under a prefix the method has none for")
	}
	bm := bunMethod("@scope/agent", Requirement{Program: "bun"})
	got, err := bm.InstallArgv(Vars{Package: bm.Package, Version: "1.2.3"})
	if err != nil || strings.Join(got, " ") != "bun install --global @scope/agent@1.2.3" {
		t.Fatalf("bun install: %q, %v", got, err)
	}
	got, err = bm.UpdateArgv(Vars{Package: bm.Package, Version: "1.2.4"})
	if err != nil || strings.Join(got, " ") != "bun install --global @scope/agent@1.2.4" {
		t.Fatalf("bun update: %q, %v", got, err)
	}
	if _, err := bm.InstallArgv(Vars{Package: bm.Package, Version: "1.2.3", Prefix: "/p"}); err == nil {
		t.Fatal("bun installed under a prefix it has none for")
	}
	ompUnix, _ := Lookup("linux", "omp")
	got, err = ompUnix.Methods[0].InstallArgv(Vars{Version: "1.2.3", Script: "/tmp/install"})
	if err != nil || strings.Join(got, " ") != "bash /tmp/install --binary --ref v1.2.3" {
		t.Fatalf("omp unix install: %q, %v", got, err)
	}
	got, err = ompUnix.Methods[0].UpdateArgv(Vars{Version: "1.2.4", Script: "/tmp/install"})
	if err != nil || strings.Join(got, " ") != "bash /tmp/install --binary --ref v1.2.4" {
		t.Fatalf("omp unix update: %q, %v", got, err)
	}
	// Channel fallbacks ("latest" or empty) omit --ref rather than
	// producing an invalid git ref like "vlatest".
	for _, ver := range []string{"latest", ""} {
		got, err = ompUnix.Methods[0].InstallArgv(Vars{Version: ver, Script: "/tmp/install"})
		if err != nil || strings.Join(got, " ") != "bash /tmp/install --binary" {
			t.Fatalf("omp unix install (%q): %q, %v", ver, got, err)
		}
		got, err = ompUnix.Methods[0].UpdateArgv(Vars{Version: ver, Script: "/tmp/install"})
		if err != nil || strings.Join(got, " ") != "bash /tmp/install --binary" {
			t.Fatalf("omp unix update (%q): %q, %v", ver, got, err)
		}
	}
	ompWin, _ := Lookup("windows", "omp")
	got, err = ompWin.Methods[0].UpdateArgv(Vars{Version: "1.2.4", Script: `C:\tmp\install.ps1`})
	if err != nil || strings.Join(got, " ") != `powershell -NoProfile -NonInteractive -ExecutionPolicy Bypass -File C:\tmp\install.ps1 -Binary -Ref v1.2.4` {
		t.Fatalf("omp win update: %q, %v", got, err)
	}
	got, err = ompWin.Methods[0].UpdateArgv(Vars{Version: "latest", Script: `C:\tmp\install.ps1`})
	if err != nil || strings.Join(got, " ") != `powershell -NoProfile -NonInteractive -ExecutionPolicy Bypass -File C:\tmp\install.ps1 -Binary` {
		t.Fatalf("omp win update (latest): %q, %v", got, err)
	}
}

func TestAntigravityACPIsAutomaticAndLocateOnly(t *testing.T) {
	r, ok := Lookup("linux", "agy-acp")
	if !ok || !r.Automatic || !r.LocateOnly || r.Plugin != "agy-acp" || !slices.Equal(r.Names, []string{"agy"}) {
		t.Fatalf("recipe: %+v", r)
	}
}
