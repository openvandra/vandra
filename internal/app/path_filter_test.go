package app

import (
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

	// An explicit PrivatePathsFile outside StateDir is itself protected.
	outsideCfg := filepath.Join(t.TempDir(), "custom-private-paths.json")
	if err := os.WriteFile(outsideCfg, cfgBody, 0o600); err != nil {
		t.Fatal(err)
	}
	customApp := &App{Home: home, PrivatePathsFile: outsideCfg}
	if _, err := queryPathRead(t, customApp, pf, peer, &apppb.ReadPath{Path: outsideCfg}); rejectionCode(err) != "forbidden" {
		t.Fatalf("reading PrivatePathsFile itself: got %v, want forbidden", err)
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
	tooManyJSON, err := json.Marshal(localPrivatePaths{ConfigNames: tooMany})
	if err != nil {
		t.Fatal(err)
	}
	rootPrefixJSON, err := json.Marshal(localPrivatePaths{
		Prefixes: []string{filepath.VolumeName(home) + string(filepath.Separator)},
	})
	if err != nil {
		t.Fatal(err)
	}
	oversized := `{"paths":["` + strings.Repeat("a", maxPrivatePathsFile+1) + `"]}`

	cases := []struct {
		name string
		body string
	}{
		{"malformed-json", `{not json`},
		{"unknown-field", `{"prefix":["~/.example"]}`},
		{"trailing-data", `{"config_names":["example"]}{}`},
		{"relative-path", `{"paths":["relative/secret"]}`},
		{"home-traversal", `{"paths":["~/../outside"]}`},
		{"config-abs", `{"config_names":["/etc/secret"]}`},
		{"config-traversal", `{"config_names":["../.ssh"]}`},
		{"empty-entry", `{"prefixes":[""]}`},
		{"root-prefix", string(rootPrefixJSON)},
		{"too-many-rules", string(tooManyJSON)},
		{"oversized", oversized},
	}

	pf := newPathFiles()
	peer := keywire.Peer{Key: keywire.Key{25}, Role: keywire.RoleMember}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stateDir := t.TempDir()
			cfgPath := filepath.Join(stateDir, privatePathsFileName)
			if err := os.WriteFile(cfgPath, []byte(tc.body), 0o600); err != nil {
				t.Fatal(err)
			}
			a := &App{Home: home, StateDir: stateDir}
			if _, err := queryPathRead(t, a, pf, peer, &apppb.ReadPath{Path: okFile}); rejectionCode(err) != "forbidden" {
				t.Fatalf("case %s: got %v, want forbidden (fail closed)", tc.name, err)
			}
		})
	}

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
