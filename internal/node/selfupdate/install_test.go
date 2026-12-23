package selfupdate

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCanonicalDigest(t *testing.T) {
	server := newReleaseServer(t, []byte("package"))
	file := server.fileEntry()
	file.SHA256 = strings.ToUpper(file.SHA256)
	server.publishFile(100, server.key, file)
	updater := server.updater("linux-amd64", filepath.Join(t.TempDir(), "vandra"))
	release, ok, err := updater.Check(t.Context())
	if err != nil || !ok || release.File.SHA256 != strings.ToLower(file.SHA256) {
		t.Fatalf("digest: %q %v", release.File.SHA256, err)
	}
}

func TestInstallRejectsTamperedFile(t *testing.T) {
	file := []byte("the release")
	for _, tc := range []struct {
		name string
		body []byte
		f    func(File) File
	}{
		{"sha256", []byte("THE RELEASE"), nil},
		{"shorter", file[:5], nil},
		{"longer", append(append([]byte(nil), file...), "and more"...), nil},
		{"size in manifest", nil, func(f File) File { f.Size--; return f }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newReleaseServer(t, file)
			s.body = tc.body
			if tc.f != nil {
				s.publishFile(100, s.key, tc.f(s.fileEntry()))
			}
			exe := writeFile(t, filepath.Join(t.TempDir(), "vandra"), "old")
			u := s.updater("linux-amd64", exe)
			r, ok, err := u.Check(t.Context())
			if !ok || err != nil {
				t.Fatalf("Check = %v, %v", ok, err)
			}
			if err := u.Install(t.Context(), r); err == nil {
				t.Fatal("a tampered release installed")
			}
			assertFile(t, exe, "old")
			assertOnly(t, filepath.Dir(exe), "vandra")
		})
	}
}

func TestInstallAbortsOversizedDownload(t *testing.T) {
	s := newReleaseServer(t, bytes.Repeat([]byte("x"), 2048))
	exe := writeFile(t, filepath.Join(t.TempDir(), "vandra"), "old")
	u := s.updater("linux-amd64", exe)
	u.MaxDownload = 1024
	r, _, err := u.Check(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := u.Install(t.Context(), r); err == nil {
		t.Fatal("a release over the bound installed")
	}
	// A server sending more than the manifest says is cut off there.
	s.body = bytes.Repeat([]byte("x"), 4096)
	u.MaxDownload = 0
	if err := u.Install(t.Context(), r); err == nil {
		t.Fatal("a download beyond its size installed")
	}
	assertFile(t, exe, "old")
}

func TestInstallAppRequiresRunningAppsTeam(t *testing.T) {
	for _, tc := range []struct {
		name, team string
		verify     error
		installed  bool
	}{
		{"same team", "TEAM1", nil, true},
		{"other team", "TEAM2", nil, false},
		{"unsigned", "", nil, false},
		{"invalid signature", "TEAM1", errors.New("invalid"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newReleaseServer(t, []byte("zip"))
			parent := t.TempDir()
			bundle := filepath.Join(parent, "Vandra.app")
			exe := writeFile(t, filepath.Join(bundle, "Contents", "Helpers", "vandra"), "old")
			u := s.updater("darwin-arm64", exe)
			u.Unpack = func(_ context.Context, _, dir string) error {
				writeFile(t, filepath.Join(dir, appName, "Contents", "Helpers", "vandra"), "new")
				return nil
			}
			u.Codesign = fakeCodesign{bundle: bundle, team: tc.team, verify: tc.verify}
			r, _, err := u.Check(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			err = u.Install(t.Context(), r)
			if tc.installed != (err == nil) {
				t.Fatalf("Install = %v", err)
			}
			want := "old"
			if tc.installed {
				want = "new"
			}
			assertFile(t, exe, want)
			assertOnly(t, parent, "Vandra.app")
		})
	}
}

func TestInstallAppNeedsAppBundle(t *testing.T) {
	s := newReleaseServer(t, []byte("zip"))
	u := s.updater("darwin-arm64", writeFile(t, filepath.Join(t.TempDir(), "vandra"), "old"))
	if u.Unsupported() == "" {
		t.Fatal("a Node outside the app may install the app")
	}
}

// fakeCodesign signs bundle with TEAM1 and anything else with team.
type fakeCodesign struct {
	bundle, team string
	verify       error
}

func (c fakeCodesign) Verify(context.Context, string, string) error { return c.verify }

func (c fakeCodesign) Team(_ context.Context, app string) (string, error) {
	if app == c.bundle {
		return "TEAM1", nil
	}
	return c.team, nil
}

func writeFile(t *testing.T, path, text string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func assertFile(t *testing.T, path, want string) {
	t.Helper()
	if b, err := os.ReadFile(path); err != nil || string(b) != want {
		t.Fatalf("%s = %q, %v; want %q", path, b, err, want)
	}
}

// assertOnly fails unless dir holds just name: nothing left of an update.
func assertOnly(t *testing.T, dir, name string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != name {
		t.Fatalf("%s holds %v, want only %s", dir, entries, name)
	}
}

func TestUpdateToolEnvironment(t *testing.T) {
	t.Setenv("VANDRA_SYNTHETIC_PRIVATE", "not-for-tools")
	cmd := updateTool(t.Context(), "/usr/bin/codesign", "--version")
	for _, v := range cmd.Environ() {
		if v == "VANDRA_SYNTHETIC_PRIVATE=not-for-tools" {
			t.Fatal("update tool inherited a private variable")
		}
	}
}

// A release that fails its trial start is given up before anything of the
// running Node stops, and is started under the name the system needs.
func TestInstallGivesUpAReleaseThatDoesNotStart(t *testing.T) {
	for _, test := range []struct {
		platform, exe, program string
		file                   []byte
	}{
		{"linux-amd64", "vandra", "vandra", targz(t, map[string]string{"vandra": "new"})},
		{"darwin-arm64", "Vandra.app/Contents/Helpers/vandra", "Vandra.app/Contents/Helpers/vandra", []byte("zip")},
		{"windows-amd64", "vandra.exe", "vandra.exe", zipped(t, "vandra.exe")},
		{"windows-amd64", "bin/vandra.exe", "bin/vandra.exe", zipped(t, "Vandra.exe", "bin/vandra.exe")},
	} {
		s := newReleaseServer(t, test.file)
		dir := t.TempDir()
		exe := writeFile(t, filepath.Join(dir, test.exe), "old")
		if test.exe == "bin/vandra.exe" {
			writeFile(t, filepath.Join(dir, "Vandra.exe"), "old")
		}
		u := s.updater(test.platform, exe)
		if test.platform == "darwin-arm64" {
			u.Codesign = fakeCodesign{bundle: filepath.Join(dir, appName), team: "TEAM1"}
			u.Unpack = func(_ context.Context, _, destination string) error {
				writeFile(t, filepath.Join(destination, test.exe), "new")
				return nil
			}
		}
		u.Trial = func(_ context.Context, program string) error {
			if !strings.HasSuffix(filepath.ToSlash(program), "/"+test.program) {
				t.Errorf("%s: starts %s", test.exe, program)
			}
			return errors.New("synthetic")
		}
		u.Ready = func(context.Context) (func(), error) {
			t.Errorf("%s: the Node made ready to restart", test.exe)
			return func() {}, nil
		}
		r, _, err := u.Check(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if failed, ok := errors.AsType[*StageError](u.Install(t.Context(), r)); !ok || failed.Stage != StageTrial {
			t.Errorf("%s: installed, or failed elsewhere: %+v", test.exe, failed)
		}
		assertFile(t, exe, "old")
	}
}
