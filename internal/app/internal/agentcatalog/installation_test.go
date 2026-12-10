package agentcatalog

import (
	"os"
	"path/filepath"
	"testing"
)

func TestUpdatableOnlyFromTheMethodsOwnPackage(t *testing.T) {
	pi, _ := Lookup("linux", "pi")
	claude, _ := Lookup("darwin", "claude")
	omp, _ := Lookup("linux", "omp")
	brew := claude.Methods[len(claude.Methods)-1]
	ompBunMethod := omp.Methods[len(omp.Methods)-1]
	for _, c := range []struct {
		m      Method
		target string
		ok     bool
	}{
		{pi.Methods[0], "/home/u/.local/lib/node_modules/@earendil-works/pi-coding-agent/dist/bundle/cli.js", true},
		{pi.Methods[0], "/home/u/.local/lib/node_modules/@mariozechner/pi-coding-agent/dist/cli.js", false},
		{pi.Methods[0], `C:\Users\u\AppData\Roaming\npm\node_modules\@earendil-works\pi-coding-agent\dist\bundle\cli.js`, true},
		{pi.Methods[0], "/home/u/.local/bin/pi", false},
		{ompBunMethod, "/home/u/.bun/install/global/node_modules/@oh-my-pi/pi-coding-agent/dist/cli.js", true},
		{ompBunMethod, "/home/u/.bun/install/global/node_modules/@other/pi-coding-agent/dist/cli.js", false},
		{omp.Methods[0], "/home/u/.local/bin/omp", true},
		{brew, "/opt/homebrew/Caskroom/claude-code/2.1.326/claude", true},
		{brew, "/opt/homebrew/Caskroom/claude-code@latest/2.1.332/claude", false},
		{claude.Methods[0], "/home/u/.local/share/claude/versions/2.1.332", true},
	} {
		if err := c.m.Updatable(c.target); (err == nil) != c.ok {
			t.Errorf("%v %s: %v", c.m.Method, c.target, err)
		}
	}
}

func TestOmpMethodsByPlatform(t *testing.T) {
	win, ok := Lookup("windows", "omp")
	if !ok || len(win.Methods) != 1 || win.Methods[0].Method != native {
		t.Fatalf("windows omp methods = %+v", win.Methods)
	}
	for _, goos := range []string{"linux", "darwin"} {
		r, ok := Lookup(goos, "omp")
		if !ok || len(r.Methods) != 2 || r.Methods[0].Method != native || r.Methods[1].Method != bun {
			t.Fatalf("%s omp methods = %+v", goos, r.Methods)
		}
	}
}

func TestRecipeNativePatterns(t *testing.T) {
	none := func(string) string { return "" }
	ompLinux, _ := Lookup("linux", "omp")
	if got := ompLinux.Native("linux", "/home/u", none); len(got) != 1 || got[0] != filepath.Join("/home/u", ".local", "bin", "omp") {
		t.Fatalf("linux omp native = %q", got)
	}
	ompWin, _ := Lookup("windows", "omp")
	env := func(k string) string {
		if k == "LOCALAPPDATA" {
			return `/localappdata`
		}
		return ""
	}
	if got := ompWin.Native("windows", "/home/u", env); len(got) != 1 || got[0] != filepath.Join("/localappdata", "omp", "omp.exe") {
		t.Fatalf("windows omp native = %q", got)
	}
	codexWin, _ := Lookup("windows", "codex")
	if got := codexWin.Native("windows", "/home/u", env); len(got) != 1 || got[0] != filepath.Join("/localappdata", "Programs", "OpenAI", "Codex", "bin", "codex.exe") {
		t.Fatalf("windows codex native = %q", got)
	}
	// pi's link may be in any of several directories; what it leads to
	// is matched, and never searched, so pi is not found twice.
	pi, _ := Lookup("linux", "pi")
	launcher := filepath.Join("/home/u", ".pi", "agent", "bin", "pi")
	if got := pi.Native("linux", "/home/u", none); len(got) != 1 || got[0] != launcher {
		t.Fatalf("linux pi native = %q", got)
	}
	for _, d := range pi.Dirs("linux", "/home/u", none) {
		if d == filepath.Dir(launcher) {
			t.Fatalf("pi's launcher directory is searched: %q", d)
		}
	}
	if piWin, _ := Lookup("windows", "pi"); piWin.Native("windows", "/home/u", env) != nil {
		t.Fatal("pi's managed install is not on Windows")
	}
}

func TestRequirementMinimum(t *testing.T) {
	q := Requirement{Program: "node", Min: "22.19.0"}
	for out, ok := range map[string]bool{"v22.19.0\n": true, "v24.1.0": true, "v22.18.1": false, "v20.6.0": false, "": false} {
		if (q.Problem(out) == "") != ok {
			t.Errorf("%q: %q", out, q.Problem(out))
		}
	}
	if (Requirement{Program: "npm"}).Problem("") != "" {
		t.Error("a requirement with no minimum failed")
	}
	omp, ok := Lookup("linux", "omp")
	if !ok || len(omp.Methods) < 2 || len(omp.Methods[1].Requires) != 1 {
		t.Fatalf("omp bun method = %+v", omp.Methods)
	}
	bunReq := omp.Methods[1].Requires[0]
	for out, ok := range map[string]bool{"1.4.4\n": true, "1.5.0\n": true, "1.4.3\n": false, "1.3.14\n": false, "": false} {
		if (bunReq.Problem(out) == "") != ok {
			t.Errorf("omp bun %q: %q", out, bunReq.Problem(out))
		}
	}
}

func TestChannelFollowsClaudesSettings(t *testing.T) {
	home := t.TempDir()
	claude, _ := Lookup("linux", "claude")
	none := func(string) string { return "" }
	if ch := claude.Channel(home, none); ch != "" || claude.Methods[0].LatestFor(ch).URL != claudeLatest.URL {
		t.Fatalf("no settings: %q", ch)
	}
	write := func(body string) {
		if err := os.MkdirAll(filepath.Join(home, ".claude"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(home, ".claude", "settings.json"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(`{"autoUpdatesChannel":"stable","env":{"X":"y"}}`)
	ch := claude.Channel(home, none)
	if src := claude.Methods[0].LatestFor(ch); ch != "stable" || src.Kind != SourceNPM || src.Channel != "stable" {
		t.Fatalf("stable: %q %v", ch, src)
	}
	for _, body := range []string{`{"autoUpdatesChannel":"nightly"}`, `{not json`} {
		write(body)
		if ch := claude.Channel(home, none); ch != "" {
			t.Errorf("%s: %q", body, ch)
		}
	}
}
