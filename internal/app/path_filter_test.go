package app

import (
	"os"
	"path/filepath"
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
		{"notes-app", ".config/notes-app/account"},
		{"cloudflare", ".config/CloudFlare/nested/config"},
		{"sops", ".config/sops/age/keys.txt"},
		{"ci-runner", ".ci-runner/identity.json"},
		{"ci-runner-service", ".ci-runner-svc/identity.json"},
		{"ci-runner-prefix", ".CI-RUNNER-extra/private/data"},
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
