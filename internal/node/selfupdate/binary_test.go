//go:build !windows

package selfupdate

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func targz(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var b bytes.Buffer
	gz := gzip.NewWriter(&b)
	w := tar.NewWriter(gz)
	for name, text := range files {
		if err := w.WriteHeader(&tar.Header{Name: name, Mode: 0o755, Size: int64(len(text)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(text)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestInstallBinaryLeavesWorkingExecutable(t *testing.T) {
	s := newReleaseServer(t, targz(t, map[string]string{"./vandra": "#!/bin/sh\necho new\n"}))
	exe := filepath.Join(t.TempDir(), "vandra")
	writeFile(t, exe, "#!/bin/sh\necho old\n")
	if err := os.Chmod(exe, 0o750); err != nil {
		t.Fatal(err)
	}
	u := s.updater("linux-amd64", exe)
	r, _, err := u.Check(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := u.Install(t.Context(), r); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(exe).Output()
	if err != nil || string(out) != "new\n" {
		t.Fatalf("updated executable printed %q, %v", out, err)
	}
	if info, err := os.Stat(exe); err != nil || info.Mode().Perm() != 0o750 {
		t.Fatalf("updated executable's mode = %v, %v", info.Mode(), err)
	}
	assertOnly(t, filepath.Dir(exe), "vandra")
}

// What must end before the Node restarts ends once the release is checked
// and just before it replaces the running one, and not for a release that
// fails its check.
func TestInstallReadiesJustBeforeReplacing(t *testing.T) {
	for _, tampered := range []bool{false, true} {
		s := newReleaseServer(t, targz(t, map[string]string{"./vandra": "#!/bin/sh\necho new\n"}))
		if tampered {
			s.body = []byte("not the release")
		}
		exe := writeFile(t, filepath.Join(t.TempDir(), "vandra"), "old")
		u := s.updater("linux-amd64", exe)
		readied, resumed := 0, 0
		u.Ready = func(context.Context) (func(), error) {
			readied++
			assertFile(t, exe, "old")
			return func() { resumed++ }, nil
		}
		r, _, err := u.Check(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		err = u.Install(t.Context(), r)
		if tampered != (err != nil) || readied != map[bool]int{false: 1, true: 0}[tampered] || resumed != 0 {
			t.Fatalf("tampered %v: install %v, readied %d, resumed %d", tampered, err, readied, resumed)
		}
	}
}

func TestInstallBinaryRefusesOtherArchives(t *testing.T) {
	for name, files := range map[string]map[string]string{
		"extra file": {"vandra": "#!/bin/sh\n", "other": "x"},
		"other name": {"bin/vandra": "#!/bin/sh\n"},
		"escaping":   {"../vandra": "#!/bin/sh\n"},
	} {
		t.Run(name, func(t *testing.T) {
			s := newReleaseServer(t, targz(t, files))
			exe := writeFile(t, filepath.Join(t.TempDir(), "vandra"), "old")
			u := s.updater("linux-amd64", exe)
			r, _, err := u.Check(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if err := u.Install(t.Context(), r); err == nil {
				t.Fatal("installed")
			}
			assertFile(t, exe, "old")
		})
	}
}
