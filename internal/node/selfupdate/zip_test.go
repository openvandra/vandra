package selfupdate

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func zipped(t *testing.T, files ...string) []byte {
	t.Helper()
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	for _, name := range files {
		f, err := w.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Write([]byte("new " + name)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// A Windows release is a zip of vandra.exe, which takes the running one's
// place. The one it replaced is moved aside, where it may run on, as the
// service's supervisor does through every update; once it no longer runs,
// Tidy removes it.
func TestInstallWindowsRelease(t *testing.T) {
	dir := t.TempDir()
	exe := writeFile(t, filepath.Join(dir, "vandra.exe"), "old")
	var held []*os.File
	defer func() {
		for _, f := range held {
			_ = f.Close()
		}
	}()
	for i := range 3 {
		s := newReleaseServer(t, zipped(t, "vandra.exe"))
		u := s.updater("windows-amd64", exe)
		r, _, err := u.Check(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if err := u.Install(t.Context(), r); err != nil {
			t.Fatalf("update %d: %v", i+1, err)
		}
		assertFile(t, exe, "new vandra.exe")
		if i == 0 {
			// Open, as when it runs, Windows neither removes nor replaces it.
			entries, _ := os.ReadDir(dir)
			for _, e := range entries {
				if e.Name() != "vandra.exe" {
					f, err := os.Open(filepath.Join(dir, e.Name()))
					if err != nil {
						t.Fatal(err)
					}
					held = append(held, f)
				}
			}
		}
	}
	for _, f := range held {
		_ = f.Close()
	}
	held = nil
	Tidy(exe)
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Fatalf("%d files beside the executable", len(entries))
	}

	for _, files := range [][]string{{"vandra.exe", "other.dll"}, {"bin/vandra.exe"}, {"vandra"}} {
		s := newReleaseServer(t, zipped(t, files...))
		u := s.updater("windows-amd64", exe)
		r, _, err := u.Check(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if err := u.Install(t.Context(), r); err == nil {
			t.Fatalf("installed a zip of %v", files)
		}
		assertFile(t, exe, "new vandra.exe")
	}
}

// The Windows app's Node updates the app with it, from the app's release:
// both files or neither.
func TestInstallWindowsAppRelease(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "bin"), 0o700); err != nil {
		t.Fatal(err)
	}
	exe := writeFile(t, filepath.Join(dir, "bin", "vandra.exe"), "old")
	app := writeFile(t, filepath.Join(dir, "Vandra.exe"), "old app")
	for _, files := range [][]string{{"vandra.exe"}, {"bin/vandra.exe"}, {"Vandra.exe", "vandra.exe"}, {"Vandra.exe", "bin/vandra.exe", "other.dll"}} {
		s := newReleaseServer(t, zipped(t, files...))
		u := s.updater("windows-amd64", exe)
		r, _, err := u.Check(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if err := u.Install(t.Context(), r); err == nil {
			t.Fatalf("installed a zip of %v", files)
		}
		assertFile(t, exe, "old")
		assertFile(t, app, "old app")
	}

	s := newReleaseServer(t, zipped(t, "Vandra.exe", "bin/vandra.exe"))
	u := s.updater("windows-amd64", exe)
	if u.Package() != "windows-amd64-app" {
		t.Fatalf("the app's Node looks for %s", u.Package())
	}
	r, _, err := u.Check(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := u.Install(t.Context(), r); err != nil {
		t.Fatal(err)
	}
	assertFile(t, exe, "new bin/vandra.exe")
	assertFile(t, app, "new Vandra.exe")
}

func TestWindowsAppKeepsBothExecutablesOnFailure(t *testing.T) {
	for _, missing := range []string{windowsAppNode, windowsApp, "ready", "trial"} {
		t.Run(missing, func(t *testing.T) {
			dir, stage := t.TempDir(), t.TempDir()
			if err := os.Mkdir(filepath.Join(dir, "bin"), 0o700); err != nil {
				t.Fatal(err)
			}
			node := writeFile(t, filepath.Join(dir, "bin", "vandra.exe"), "old node")
			app := writeFile(t, filepath.Join(dir, "Vandra.exe"), "old app")
			archive := writeFile(t, filepath.Join(stage, "release"), string(zipped(t, windowsApp, windowsAppNode)))
			resumed := false
			u := Updater{Exe: node}
			u.Trial = func(_ context.Context, exe string) error {
				assertFile(t, exe, "new bin/vandra.exe")
				if missing == "trial" {
					return errors.New("trial failed")
				}
				return nil
			}
			u.Ready = func(context.Context) (func(), error) {
				if missing == "trial" {
					t.Fatal("stopped the running Node after a failed trial")
				}
				if missing == "ready" {
					return nil, context.Canceled
				}
				if err := os.Remove(filepath.Join(stage, missing)); err != nil {
					t.Fatal(err)
				}
				return func() { resumed = true }, nil
			}
			err := u.installWindowsApp(t.Context(), archive, stage, app)
			var failure *StageError
			if missing == "ready" {
				if !errors.Is(err, context.Canceled) || errors.As(err, &failure) || resumed {
					t.Fatalf("ready refusal: %v, resumed: %t", err, resumed)
				}
			} else {
				want := StageReplace
				if missing == "trial" {
					want = StageTrial
				}
				if !errors.As(err, &failure) || failure.Stage != want || resumed != (want == StageReplace) {
					t.Fatalf("failed update: %+v, resumed: %t, want stage %d", failure, resumed, want)
				}
			}
			assertFile(t, node, "old node")
			assertFile(t, app, "old app")
		})
	}
}

func TestRestoreNodeAfterTransientSharingViolation(t *testing.T) {
	dir := t.TempDir()
	aside := writeFile(t, filepath.Join(dir, "old"), "old node")
	node := writeFile(t, filepath.Join(dir, "node"), "new node")
	held := true
	err := restoreNode(aside, node, func(from, to string) error {
		if held {
			held = false
			return errSharingViolation
		}
		return os.Rename(from, to)
	})
	if err != nil {
		t.Fatal(err)
	}
	assertFile(t, node, "old node")
}
