package app

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/vandra/internal/apppb"
)

func TestPathReadPrivateLocations(t *testing.T) {
	home := t.TempDir()
	a := &App{Home: home}
	pf := newPathFiles()
	peer := keywire.Peer{Key: keywire.Key{22}, Role: keywire.RoleMember}
	read := func(path string) (*apppb.PathInfo, error) {
		return queryPathRead(t, a, pf, peer, &apppb.ReadPath{Path: path, Hidden: true})
	}
	write := func(rel string) string {
		t.Helper()
		path := filepath.Join(home, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("fixture"), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	work := filepath.Join(home, "work")
	if _, err := read(write("work/.dockerignore")); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, rel string }{
		{"cloudflare", ".config/CloudFlare/nested/config"},
		{"sops", ".config/sops/age/keys.txt"},
		{"kube", ".kube/config"},
		{"docker", ".Docker/config.json"},
		{"npm", ".NPMRC"},
		{"pypi", ".pypirc"},
		{"zsh", ".zsh_history"},
		{"bash", ".bash_history"},
		{"fish", ".local/share/fish/fish_history"},
		{"sh", ".sh_history"},
		{"ksh", ".ksh_history"},
		{"tcsh", ".history"},
		{"powershell", ".local/share/powershell/PSReadLine/ConsoleHost_history.txt"},
		{"nushell", ".config/nushell/history.sqlite3"},
		{"keychains", "Library/Keychains/login.keychain-db"},
		{"chrome", "Library/Application Support/Google/CHROME/Default/Login Data"},
		{"safari", "Library/Safari/History.db"},
		{"safari-container", "Library/Containers/com.apple.Safari/Data/Cookies"},
		{"firefox", "Library/Application Support/Firefox/Profiles/test/logins.json"},
		{"edge", "Library/Application Support/Microsoft Edge/Default/Cookies"},
		{"brave", ".config/BraveSoftware/Brave-Browser/Default/Cookies"},
		{"chromium", ".config/chromium/Default/Login Data"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			target := write(tc.rel)
			link := filepath.Join(work, tc.name)
			if err := os.Symlink(target, link); err != nil {
				t.Fatal(err)
			}
			for _, path := range []string{target, link} {
				if _, err := read(path); rejectionCode(err) != "forbidden" {
					t.Fatalf("read %s: got %v, want forbidden", path, err)
				}
			}
		})
	}
	listing, err := read(work)
	if err != nil || len(listing.GetEntries()) != 1 || listing.GetEntries()[0].GetName() != ".dockerignore" {
		t.Fatalf("listing must omit private aliases: %v, %v", listing, err)
	}
}

func TestPathReadRelocatedCredentials(t *testing.T) {
	home := t.TempDir()
	dir := t.TempDir()
	if err := os.Symlink(dir, filepath.Join(home, ".kube")); err != nil {
		t.Fatal(err)
	}
	peer := keywire.Peer{Key: keywire.Key{23}, Role: keywire.RoleMember}
	if _, err := queryPathRead(t, &App{Home: home}, newPathFiles(), peer, &apppb.ReadPath{Path: dir}); rejectionCode(err) != "forbidden" {
		t.Fatalf("relocated directory: got %v, want forbidden", err)
	}
}

func TestPathReadLocalPrivatePathsConfig(t *testing.T) {
	home := t.TempDir()
	stateDir := t.TempDir()
	xdgConfig := t.TempDir()
	externalSecret := filepath.Join(t.TempDir(), "vault", "token.txt")
	t.Setenv("XDG_CONFIG_HOME", xdgConfig)

	writeFile := func(path string) string {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("fixture"), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}

	okFile := writeFile(filepath.Join(home, "work", "notes.txt"))
	cfgFile := writeFile(filepath.Join(home, ".config", "example-tool", "account"))
	xdgFile := writeFile(filepath.Join(xdgConfig, "example-tool", "token"))
	exactHomeFile := writeFile(filepath.Join(home, ".example-exact", "secret"))
	prefixBase := writeFile(filepath.Join(home, ".example-agent", "identity.json"))
	prefixSvc := writeFile(filepath.Join(home, ".example-agent-svc", "identity.json"))
	prefixCase := writeFile(filepath.Join(home, ".EXAMPLE-AGENT-extra", "private", "data"))
	writeFile(externalSecret)

	a := &App{Home: home, StateDir: stateDir}
	pf := newPathFiles()
	peer := keywire.Peer{Key: keywire.Key{24}, Role: keywire.RoleMember}
	read := func(path string) (*apppb.PathInfo, error) {
		return queryPathRead(t, a, pf, peer, &apppb.ReadPath{Path: path, Hidden: true})
	}

	// Without a local config file, non-default directories remain readable.
	for _, path := range []string{okFile, cfgFile, xdgFile, exactHomeFile, prefixBase, prefixSvc, prefixCase, externalSecret} {
		if _, err := read(path); err != nil {
			t.Fatalf("default read %s: got %v, want allowed", path, err)
		}
	}

	// Writing private-paths.json inside StateDir takes effect immediately.
	cfgBody, err := json.Marshal(localPrivatePaths{
		ConfigNames: []string{"example-tool"},
		Paths:       []string{"~/.example-exact", filepath.Dir(externalSecret)},
		Prefixes:    []string{"~/.example-agent"},
	})
	if err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(stateDir, privatePathsFileName)
	if err := os.WriteFile(cfgPath, cfgBody, 0o600); err != nil {
		t.Fatal(err)
	}

	work := filepath.Join(home, "work")
	blocked := []struct{ name, path string }{
		{"config", cfgFile},
		{"xdg", xdgFile},
		{"exact-home", exactHomeFile},
		{"prefix-base", prefixBase},
		{"prefix-svc", prefixSvc},
		{"prefix-case", prefixCase},
		{"external-abs", externalSecret},
	}
	for _, tc := range blocked {
		link := filepath.Join(work, tc.name)
		if err := os.Symlink(tc.path, link); err != nil {
			t.Fatal(err)
		}
		for _, candidate := range []string{tc.path, link} {
			if _, err := read(candidate); rejectionCode(err) != "forbidden" {
				t.Fatalf("configured read %s (%s): got %v, want forbidden", tc.name, candidate, err)
			}
		}
	}
	if _, err := read(okFile); err != nil {
		t.Fatalf("unrelated file should remain readable: %v", err)
	}
	listing, err := read(work)
	if err != nil || len(listing.GetEntries()) != 1 || listing.GetEntries()[0].GetName() != "notes.txt" {
		t.Fatalf("listing must omit locally blocked aliases: %v, %v", listing, err)
	}

	// The private-paths.json file itself inside StateDir is protected.
	if _, err := read(cfgPath); rejectionCode(err) != "forbidden" {
		t.Fatalf("reading private-paths.json itself: got %v, want forbidden", err)
	}

	// A symlink private-paths.json pointing to a valid regular file applies its rules.
	symlinkState := t.TempDir()
	linkedTarget := filepath.Join(t.TempDir(), "shared-private-paths.json")
	if err := os.WriteFile(linkedTarget, cfgBody, 0o600); err != nil {
		t.Fatal(err)
	}
	linkedCfg := filepath.Join(symlinkState, privatePathsFileName)
	if err := os.Symlink(linkedTarget, linkedCfg); err != nil {
		t.Fatal(err)
	}
	linkedApp := &App{Home: home, StateDir: symlinkState}
	if _, err := queryPathRead(t, linkedApp, pf, peer, &apppb.ReadPath{Path: cfgFile}); rejectionCode(err) != "forbidden" {
		t.Fatalf("symlink config should block configured path: got %v, want forbidden", err)
	}
	if _, err := queryPathRead(t, linkedApp, pf, peer, &apppb.ReadPath{Path: okFile}); err != nil {
		t.Fatalf("symlink config should keep unrelated file readable: %v", err)
	}
	if _, err := queryPathRead(t, linkedApp, pf, peer, &apppb.ReadPath{Path: linkedCfg}); rejectionCode(err) != "forbidden" {
		t.Fatalf("reading symlink private-paths.json: got %v, want forbidden", err)
	}
	if _, err := queryPathRead(t, linkedApp, pf, peer, &apppb.ReadPath{Path: linkedTarget}); rejectionCode(err) != "forbidden" {
		t.Fatalf("reading symlink target private-paths.json: got %v, want forbidden", err)
	}

	// If the config breaks after file.read issues a blob handle, OpenBlob must also reject.
	okInfo, err := read(okFile)
	if err != nil {
		t.Fatalf("file.read before config break: %v", err)
	}
	if err := os.WriteFile(cfgPath, []byte(`null`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := (fileBlobs{a, pf}).OpenBlob(context.Background(), peer, okInfo.GetBlob(), nil); rejectionCode(err) != "forbidden" {
		t.Fatalf("OpenBlob after config break: got %v, want forbidden", err)
	}
}

func TestPathReadLocalConfigFailsClosed(t *testing.T) {
	home := t.TempDir()
	okFile := filepath.Join(home, "work", "readme.txt")
	if err := os.MkdirAll(filepath.Dir(okFile), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(okFile, []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}

	tooMany := make([]string, maxPrivatePathRules+1)
	for i := range tooMany {
		tooMany[i] = fmt.Sprintf("tool-%d", i)
	}
	tooManyJSON, err := json.Marshal(map[string][]string{"config_names": tooMany})
	if err != nil {
		t.Fatal(err)
	}
	rootPrefixJSON, err := json.Marshal(map[string][]string{
		"prefixes": {filepath.VolumeName(home) + string(filepath.Separator)},
	})
	if err != nil {
		t.Fatal(err)
	}
	oversized := `{"paths":["` + strings.Repeat("a", maxPrivatePathsFile+1) + `"]}`

	cases := []struct {
		name    string
		body    string
		wantErr string
	}{
		{"malformed-json", `{not json`, ""},
		{"top-level-null", `null`, "must be a JSON object"},
		{"top-level-array", `[]`, "must be a JSON object"},
		{"top-level-string", `"paths"`, "must be a JSON object"},
		{"null-config-names", `{"config_names":null}`, "must be an array of strings"},
		{"null-paths", `{"paths":null}`, "must be an array of strings"},
		{"null-prefixes", `{"prefixes":null}`, "must be an array of strings"},
		{"null-element", `{"paths":[null]}`, "entries must be strings"},
		{"duplicate-key", `{"paths":["~/.a"],"paths":["~/.b"]}`, "duplicate key"},
		{"unknown-field", `{"prefix":["~/.example"]}`, "unknown key"},
		{"trailing-data", `{"config_names":["example"]}{}`, "trailing data"},
		{"relative-path", `{"paths":["relative/secret"]}`, "must be absolute"},
		{"home-traversal", `{"paths":["~/../outside"]}`, "invalid home-relative entry"},
		{"home-double-slash", `{"paths":["~//foo"]}`, "invalid home-relative entry"},
		{"home-slash-backslash", `{"paths":["~/\\foo"]}`, ""},
		{"home-drive", `{"paths":["~/C:foo"]}`, "invalid home-relative entry"},
		{"home-cleaned-drive", `{"paths":["~/./C:foo"]}`, "invalid home-relative entry"},
		{"config-abs", `{"config_names":["/etc/secret"]}`, "must be relative"},
		{"config-backslash", `{"config_names":["example\\creds"]}`, "forward slashes"},
		{"config-drive", `{"config_names":["C:foo"]}`, "must be relative"},
		{"config-cleaned-drive", `{"config_names":["./C:foo"]}`, "invalid config_names entry"},
		{"config-traversal", `{"config_names":["../.ssh"]}`, "traverse parents"},
		{"empty-entry", `{"prefixes":[""]}`, "invalid path entry"},
		{"root-prefix", string(rootPrefixJSON), "must not be a root path"},
		{"too-many-rules", string(tooManyJSON), "exceeds rule limit"},
		{"oversized", oversized, "exceeds size limit"},
	}

	pf := newPathFiles()
	peer := keywire.Peer{Key: keywire.Key{25}, Role: keywire.RoleMember}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var gotErr error
			orig := logPrivatePathsWarn
			logPrivatePathsWarn = func(_ string, err error) { gotErr = err }
			t.Cleanup(func() { logPrivatePathsWarn = orig })

			stateDir := t.TempDir()
			cfgPath := filepath.Join(stateDir, privatePathsFileName)
			if err := os.WriteFile(cfgPath, []byte(tc.body), 0o600); err != nil {
				t.Fatal(err)
			}
			a := &App{Home: home, StateDir: stateDir}
			if _, err := queryPathRead(t, a, pf, peer, &apppb.ReadPath{Path: okFile}); rejectionCode(err) != "forbidden" {
				t.Fatalf("case %s: got %v, want forbidden (fail closed)", tc.name, err)
			}
			if gotErr == nil {
				t.Fatalf("case %s: expected warning error", tc.name)
			}
			if tc.wantErr != "" && !strings.Contains(gotErr.Error(), tc.wantErr) {
				t.Fatalf("case %s: warn err = %v, want substring %q", tc.name, gotErr, tc.wantErr)
			}
		})
	}

	t.Run("broken-symlink", func(t *testing.T) {
		stateDir := t.TempDir()
		missing := filepath.Join(t.TempDir(), "gone.json")
		if err := os.Symlink(missing, filepath.Join(stateDir, privatePathsFileName)); err != nil {
			t.Fatal(err)
		}
		a := &App{Home: home, StateDir: stateDir}
		if _, err := queryPathRead(t, a, pf, peer, &apppb.ReadPath{Path: okFile}); rejectionCode(err) != "forbidden" {
			t.Fatalf("broken symlink config: got %v, want forbidden (fail closed)", err)
		}
	})

	t.Run("directory-instead-of-file", func(t *testing.T) {
		stateDir := t.TempDir()
		if err := os.Mkdir(filepath.Join(stateDir, privatePathsFileName), 0o700); err != nil {
			t.Fatal(err)
		}
		a := &App{Home: home, StateDir: stateDir}
		if _, err := queryPathRead(t, a, pf, peer, &apppb.ReadPath{Path: okFile}); rejectionCode(err) != "forbidden" {
			t.Fatalf("directory config: got %v, want forbidden (fail closed)", err)
		}
	})
}

func TestPathReadSymlinkedHomePrefixTarget(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	realHome := filepath.Join(root, "real-home")
	aliasHome := filepath.Join(root, "alias-home")
	outside := filepath.Join(root, "outside-vault")
	if err := os.MkdirAll(realHome, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(realHome, aliasHome); err != nil {
		t.Fatal(err)
	}
	secret := filepath.Join(outside, "token.txt")
	if err := os.MkdirAll(outside, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(secret, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(realHome, ".example-agent-svc")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(realHome, ".zsh_history-extra")); err != nil {
		t.Fatal(err)
	}

	stateDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(stateDir, privatePathsFileName), []byte(`{"prefixes":["~/.example-agent"]}`), 0o600); err != nil {
		t.Fatal(err)
	}

	a := &App{Home: aliasHome, StateDir: stateDir}
	pf := newPathFiles()
	peer := keywire.Peer{Key: keywire.Key{27}, Role: keywire.RoleMember}
	for _, target := range []string{
		filepath.Join(aliasHome, ".example-agent-svc", "token.txt"),
		filepath.Join(realHome, ".example-agent-svc", "token.txt"),
		filepath.Join(aliasHome, ".zsh_history-extra", "token.txt"),
		filepath.Join(realHome, ".zsh_history-extra", "token.txt"),
	} {
		if _, err := queryPathRead(t, a, pf, peer, &apppb.ReadPath{Path: target}); rejectionCode(err) != "forbidden" {
			t.Fatalf("symlinked home prefix %s: got %v, want forbidden", target, err)
		}
	}
}

func TestPathReadLocalConfigWarnDeduplicated(t *testing.T) {
	home := t.TempDir()
	stateDir := t.TempDir()
	okFile := filepath.Join(home, "work", "readme.txt")
	if err := os.MkdirAll(filepath.Dir(okFile), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(okFile, []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(stateDir, privatePathsFileName)

	var warns []string
	orig := logPrivatePathsWarn
	logPrivatePathsWarn = func(_ string, err error) {
		warns = append(warns, err.Error())
	}
	t.Cleanup(func() { logPrivatePathsWarn = orig })

	a := &App{Home: home, StateDir: stateDir}
	pf := newPathFiles()
	peer := keywire.Peer{Key: keywire.Key{28}, Role: keywire.RoleMember}
	read := func() error {
		_, err := queryPathRead(t, a, pf, peer, &apppb.ReadPath{Path: okFile})
		return err
	}

	// Same broken config across repeated reads logs only once.
	if err := os.WriteFile(cfgPath, []byte(`null`), 0o600); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		if err := read(); rejectionCode(err) != "forbidden" {
			t.Fatalf("got %v, want forbidden", err)
		}
	}
	if len(warns) != 1 {
		t.Fatalf("warns after identical errors = %d (%v), want 1", len(warns), warns)
	}

	// A different error logs again once.
	if err := os.WriteFile(cfgPath, []byte(`{"paths":null}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := read(); rejectionCode(err) != "forbidden" {
			t.Fatalf("got %v, want forbidden", err)
		}
	}
	if len(warns) != 2 {
		t.Fatalf("warns after changed error = %d (%v), want 2", len(warns), warns)
	}

	// Recovering clears state, so breaking again with the earlier error logs again.
	if err := os.WriteFile(cfgPath, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := read(); err != nil {
		t.Fatalf("recovered config: got %v, want allowed", err)
	}
	if err := os.WriteFile(cfgPath, []byte(`{"paths":null}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := read(); rejectionCode(err) != "forbidden" {
		t.Fatalf("broken again: got %v, want forbidden", err)
	}
	if len(warns) != 3 {
		t.Fatalf("warns after recovery and re-break = %d (%v), want 3", len(warns), warns)
	}

	// Removing the broken file also clears warn state, so breaking again logs again.
	if err := os.Remove(cfgPath); err != nil {
		t.Fatal(err)
	}
	if err := read(); err != nil {
		t.Fatalf("removed config: got %v, want allowed", err)
	}
	if err := os.WriteFile(cfgPath, []byte(`{"paths":null}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := read(); rejectionCode(err) != "forbidden" {
		t.Fatalf("broken after removal: got %v, want forbidden", err)
	}
	if len(warns) != 4 {
		t.Fatalf("warns after removal recovery and re-break = %d (%v), want 4", len(warns), warns)
	}
}

func TestValidatePrivatePathRulesCrossPlatform(t *testing.T) {
	t.Run("config-names", func(t *testing.T) {
		for _, windows := range []bool{false, true} {
			want := "example/sub"
			if windows {
				want = `example\sub`
			}
			got, err := validateConfigNameForOS("example/sub", windows)
			if err != nil || got != want {
				t.Fatalf("windows=%v valid config_name: got (%q, %v), want (%q, nil)", windows, got, err, want)
			}
			for _, bad := range []string{
				"", " ", " example", "example\\sub", "/etc", "~", "~/foo",
				"C:foo", "c:foo/bar", "./C:foo", "a/../C:foo", "../secret", ".",
			} {
				if _, err := validateConfigNameForOS(bad, windows); err == nil {
					t.Errorf("windows=%v config_name %q: want error", windows, bad)
				}
			}
		}
	})

	t.Run("unix-paths", func(t *testing.T) {
		const unixHome = "/var/tmp/acct"
		for _, tc := range []struct{ raw, want string }{
			{"~/.example", "/var/tmp/acct/.example"},
			{"~/.config/example", "/var/tmp/acct/.config/example"},
			{"/opt/vault/secrets", "/opt/vault/secrets"},
		} {
			got, err := expandConfiguredPathForOS(unixHome, tc.raw, false)
			if err != nil || got != tc.want {
				t.Fatalf("unix expand %q: got (%q, %v), want (%q, nil)", tc.raw, got, err, tc.want)
			}
		}
		for _, bad := range []string{
			"", "~", "~/", "~user/a", `~\.example`, `~\a\b`, `/opt/a\b`,
			"~//foo", `~/\foo`, "~/C:foo", "~/./C:foo", "~/../etc", "relative/path", "C:\\vault",
		} {
			if _, err := expandConfiguredPathForOS(unixHome, bad, false); err == nil {
				t.Errorf("unix expand %q: want error", bad)
			}
		}
		if _, _, ok := splitPrefixForOS("/", false); ok {
			t.Fatal("unix root prefix / must be rejected")
		}
		if d, b, ok := splitPrefixForOS("/var/tmp/acct/.example", false); !ok || d != "/var/tmp/acct" || b != ".example" {
			t.Fatalf("unix splitPrefix: got (%q, %q, %v)", d, b, ok)
		}
	})

	t.Run("windows-paths", func(t *testing.T) {
		const winHome = `C:\work\acct`
		for _, tc := range []struct{ raw, want string }{
			{`~/.example`, `C:\work\acct\.example`},
			{`~\.example`, `C:\work\acct\.example`},
			{`~\sub\creds`, `C:\work\acct\sub\creds`},
			{`~/sub/creds`, `C:\work\acct\sub\creds`},
			{`C:\vault\secrets`, `C:\vault\secrets`},
			{`C:/vault/secrets`, `C:\vault\secrets`},
			{`\\fileserver\share\vault`, `\\fileserver\share\vault`},
		} {
			got, err := expandConfiguredPathForOS(winHome, tc.raw, true)
			if err != nil || got != tc.want {
				t.Fatalf("windows expand %q: got (%q, %v), want (%q, nil)", tc.raw, got, err, tc.want)
			}
		}
		for _, bad := range []string{
			"", "~", "~/", `~\`, "~user/a",
			"~//foo", `~/\foo`, `~\/foo`, `~\\foo`,
			"~/C:foo", `~\C:foo`, "~/./C:foo", `~\.\C:foo`,
			"~/../outside", `~\..\outside`,
			"C:foo", "c:relative\\dir", `\Windows`, `/etc/secret`, "relative\\dir",
			`\\onlyhost`, `\\?\C:\vault`, `\\?\UNC\fileserver\share\vault`, `//?/C:/vault`, `\\.\C:\vault`,
		} {
			if _, err := expandConfiguredPathForOS(winHome, bad, true); err == nil {
				t.Errorf("windows expand %q: want error", bad)
			}
		}
		for _, root := range []string{`C:\`, `\\fileserver\share`} {
			if _, _, ok := splitPrefixForOS(root, true); ok {
				t.Errorf("windows root prefix %q must be rejected", root)
			}
		}
		if d, b, ok := splitPrefixForOS(`C:\work\acct\.example`, true); !ok || d != `C:\work\acct` || b != ".example" {
			t.Fatalf("windows splitPrefix: got (%q, %q, %v)", d, b, ok)
		}
		if d, b, ok := splitPrefixForOS(`C:\.example`, true); !ok || d != `C:\` || b != ".example" {
			t.Fatalf("windows drive-root child splitPrefix: got (%q, %q, %v)", d, b, ok)
		}
	})
}
