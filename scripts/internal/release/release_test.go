package release

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/ed25519"
	"crypto/rand"
	"debug/buildinfo"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strings"
	"testing"

	"github.com/openvandra/vandra/internal/node/selfupdate"
	"github.com/openvandra/vandra/scripts/internal/gates"
)

func TestReleaseSource(t *testing.T) {
	t.Chdir(t.TempDir())
	git := func(args ...string) {
		t.Helper()
		if _, err := gates.Git(args...); err != nil {
			t.Fatal(err)
		}
	}
	git("init", "-q")
	if err := os.MkdirAll("internal/exit", 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("internal/exit/protection.go", []byte("package exit\nconst exitProtectionEnabled=false"), 0600); err != nil {
		t.Fatal(err)
	}
	git("add", ".")
	commit := func() {
		git("-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "-c", "commit.gpgsign=false", "commit", "--allow-empty", "-qm", "fixture")
	}
	commit()
	git("update-ref", "refs/remotes/origin/main", "HEAD")
	src, err := gates.Check("HEAD", "1.2.3")
	if err != nil {
		t.Fatal(err)
	}
	check := func(build, ok bool) {
		t.Helper()
		b, _ := json.Marshal(src)
		if _, err := checkSource(b, "1.2.3", build); (err == nil) != ok {
			t.Fatalf("expected %v, got %v", ok, err)
		}
	}
	check(true, true)
	commit()
	check(true, false)
	check(false, true)
	src.Tree = "wrong"
	check(false, false)
	src, err = gates.Check("HEAD", "1.2.3")
	if err != nil {
		t.Fatal(err)
	}
	check(false, false)
	git("update-ref", "refs/remotes/origin/main", "HEAD")
	src.Version = "1.2.4"
	check(false, false)
}

func TestReleaseAssets(t *testing.T) {
	dir := t.TempDir()
	write := func(name, contents string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range platforms {
		write(name, name)
	}
	for _, name := range []string{"Vandra.dmg", "Vandra-Setup-amd64.exe", "Vandra-Setup-arm64.exe", "SOURCE", "NOTES.md", "SHA256SUMS", "RELEASE.sig", "stable.json"} {
		write(name, name)
	}
	_, sums, files, err := assets(dir, true, false)
	if err != nil {
		t.Fatal(err)
	}
	key, secret, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	source := []byte("SOURCE")
	signed := statement(source, sums)
	sig := ed25519.Sign(secret, signed)
	if ed25519.Verify(key, statement(source, append(sums, 'x')), sig) {
		t.Fatal("changed checksums accepted")
	}
	for _, name := range []string{"Vandra.dmg", "Vandra-Setup-arm64.exe"} {
		write(name, "replaced")
		_, changed, _, err := assets(dir, true, false)
		if err != nil || bytes.Equal(changed, sums) {
			t.Fatal("replaced asset not detected")
		}
		write(name, name)
	}
	const prefix = "https://example.invalid/download/v1.2.3/"
	entries := map[string]selfupdate.File{}
	for platform, name := range platforms {
		f := files[name]
		f.URL = prefix + name
		entries[platform] = f
	}
	envelope := func(body, signature []byte) []byte {
		b, _ := json.Marshal(map[string][]byte{"manifest": body, "signature": signature})
		return b
	}
	sign := func() []byte {
		b, _ := json.Marshal(map[string]any{"version": "1.2.3", "built": 1, "files": entries})
		return envelope(b, ed25519.Sign(secret, b))
	}
	good := sign()
	if err := manifest(good, key, "1.2.3", prefix, files); err != nil {
		t.Fatal(err)
	}
	if manifest(good, key, "1.2.4", prefix, files) == nil || manifest(good, key, "1.2.3", prefix+"other/", files) == nil || manifest(envelope(signed, sig), key, "1.2.3", prefix, files) == nil {
		t.Fatal("invalid release accepted")
	}
	f := entries["android"]
	f.Size++
	entries["android"] = f
	if manifest(sign(), key, "1.2.3", prefix, files) == nil {
		t.Fatal("wrong size accepted")
	}
	write("extra", "unexpected")
	if _, _, _, err = assets(dir, true, false); err == nil {
		t.Fatal("extra asset")
	}
	if err = os.Remove(filepath.Join(dir, "SOURCE")); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err = assets(dir, true, false); err == nil {
		t.Fatal("missing source")
	}
}

func TestArchiveEntries(t *testing.T) {
	dir := t.TempDir()
	zipped := func(names ...string) string {
		f, err := os.CreateTemp(dir, "*.zip")
		if err != nil {
			t.Fatal(err)
		}
		p := f.Name()
		w := zip.NewWriter(f)
		for _, name := range names {
			if _, err = w.Create(name); err != nil {
				t.Fatal(err)
			}
		}
		if err = errors.Join(w.Close(), f.Close()); err != nil {
			t.Fatal(err)
		}
		return p
	}
	tarred := func(names ...string) string {
		var b bytes.Buffer
		z := gzip.NewWriter(&b)
		w := tar.NewWriter(z)
		for _, name := range names {
			if err := w.WriteHeader(&tar.Header{Name: name, Mode: 0755, Typeflag: tar.TypeReg}); err != nil {
				t.Fatal(err)
			}
		}
		if err := errors.Join(w.Close(), z.Close()); err != nil {
			t.Fatal(err)
		}
		p := filepath.Join(dir, "release.tar.gz")
		if err := os.WriteFile(p, b.Bytes(), 0600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	if uniqueEntries(zipped("bin/", "bin/vandra.exe", "Vandra.exe")) != nil || uniqueEntries(tarred("vandra", "LICENSE")) != nil {
		t.Fatal("distinct entries refused")
	}
	if uniqueEntries(zipped("bin/vandra.exe", "Vandra.exe", "bin/vandra.exe")) == nil || uniqueEntries(zipped("bin/vandra.exe", "BIN/Vandra.exe")) == nil || uniqueEntries(tarred("vandra", "./vandra")) == nil {
		t.Fatal("an archive naming the binary twice was accepted")
	}
}

func TestMountedHelperLink(t *testing.T) {
	mount := t.TempDir()
	if err := os.MkdirAll(filepath.Join(mount, "Vandra.app", "Contents"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(mount, "Vandra.app", "Contents", "Helpers")); err != nil {
		t.Fatal(err)
	}
	if err := checkMounted(mount, "Vandra.app/Contents/Helpers/vandra", "target"); err == nil || !strings.Contains(err.Error(), "not part of the image") {
		t.Fatalf("linked helper accepted: %v", err)
	}
}

func TestPublishRefusesTestBuild(t *testing.T) {
	if _, _, err := Check(t.TempDir(), "1.2.3-test", "example/releases", "publish"); err == nil || !strings.Contains(err.Error(), "never published") {
		t.Fatalf("test build published: %v", err)
	}
}

func TestVCS(t *testing.T) {
	stamp := func(revision, modified string) *debug.BuildInfo {
		return &debug.BuildInfo{Settings: []debug.BuildSetting{{Key: "vcs.revision", Value: revision}, {Key: "vcs.modified", Value: modified}}}
	}
	if !vcs(stamp("target", "false"), "target") || vcs(stamp("target", "false"), "other") || vcs(stamp("target", "true"), "target") || vcs(nil, "target") || vcs(&debug.BuildInfo{}, "target") {
		t.Fatal("incorrect binary provenance")
	}
}

// Changing SHA256SUMS alone, the signed statement, is caught where
// signing and publishing check the release.
func TestChecksumsAloneChanged(t *testing.T) {
	t.Chdir(t.TempDir())
	if _, err := gates.Git("init", "-q"); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll("internal/exit", 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("internal/exit/protection.go", []byte("package exit\n\nconst exitProtectionEnabled = false\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"add", "."}, {"-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "-c", "commit.gpgsign=false", "commit", "-qm", "fixture"}, {"update-ref", "refs/remotes/origin/main", "HEAD"}} {
		if _, err := gates.Git(args...); err != nil {
			t.Fatal(err)
		}
	}
	src, err := gates.Check("HEAD", "1.2.3")
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join("bin", "release", "v1.2.3")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	source, _ := json.Marshal(src)
	write := func(name string, b []byte) {
		if err := os.WriteFile(filepath.Join(dir, name), b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("SOURCE", source)
	for _, name := range platforms {
		write(name, []byte(name))
	}
	for _, name := range []string{"Vandra.dmg", "Vandra-Setup-amd64.exe", "Vandra-Setup-arm64.exe", "NOTES.md", "stable.json", "SHA256SUMS"} {
		write(name, []byte(name))
	}
	_, sums, _, err := assets(dir, false, false)
	if err != nil {
		t.Fatal(err)
	}
	// The same names, one sum changed by a hex digit.
	digit := bytes.Clone(sums)
	if digit[0] == '0' {
		digit[0] = '1'
	} else {
		digit[0] = '0'
	}
	for _, changed := range [][]byte{bytes.Replace(sums, []byte("  Vandra.dmg"), []byte("  Vandra.dmg "), 1), digit} {
		write("SHA256SUMS", changed)
		if _, _, err := Check(dir, "1.2.3", "example/releases", "sign"); err == nil || !strings.Contains(err.Error(), "checksums") {
			t.Fatalf("changed checksums signed: %v", err)
		}
	}
}

// testdata/setup-slt.txt is 7zz l -slt of a released Setup, its web
// files left out.
func TestInstallerListing(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("testdata", "setup-slt.txt"))
	if err != nil {
		t.Fatal(err)
	}
	names, err := parseSLT(string(b))
	if err != nil || !slices.Contains(names, "bin/vandra.exe") || !slices.Contains(names, "Vandra.exe") || slices.Contains(names, "SETUP") {
		t.Fatalf("entries %q: %v", names, err)
	}
	if _, err := parseSLT(strings.ReplaceAll(string(b), "Path = bin/vandra.exe", "Path = bin/other.exe")); err == nil {
		t.Fatal("listing without the Node accepted")
	}
	if _, err := parseSLT("7-Zip\nPath = SETUP\nType = Nsis\n"); err == nil {
		t.Fatal("listing without entries accepted")
	}
}

func TestArchiveMemberMustBeStampedGo(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "vandra-app-windows-amd64.zip")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	w := zip.NewWriter(f)
	member, err := w.Create("Vandra.exe")
	if err == nil {
		_, err = member.Write([]byte("not a Go binary"))
	}
	if err = errors.Join(err, w.Close(), f.Close()); err != nil {
		t.Fatal(err)
	}
	if checkMember(dir, path, filepath.Base(path), "Vandra.exe", "target") == nil {
		t.Fatal("unstamped app accepted")
	}
	if checkMember(dir, path, filepath.Base(path), "bin/vandra.exe", "target") == nil {
		t.Fatal("missing Node accepted")
	}
}

// A Go binary taken out of an archive is read for its stamp in process,
// without being made executable; anything else is not read as one.
func TestExtractedBinaryIsReadable(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "vandra-app-windows-amd64.zip")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	w := zip.NewWriter(f)
	member, err := w.Create("Vandra.exe")
	if err == nil {
		_, err = member.Write(b)
	}
	if err = errors.Join(err, w.Close(), f.Close()); err != nil {
		t.Fatal(err)
	}
	out, err := extractMember(dir, path, filepath.Base(path), "Vandra.exe")
	if err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(out)
	if err != nil || st.Mode().Perm()&0o111 != 0 {
		t.Fatalf("extracted member executable: %v", err)
	}
	// go test stamps no VCS revision, so the package path shows the read.
	if info, err := buildinfo.ReadFile(out); err != nil || info.Path == "" || info.GoVersion == "" {
		t.Fatalf("no build info read: %v", err)
	}
	if err := os.WriteFile(out, []byte("not a Go binary"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := buildinfo.ReadFile(out); err == nil {
		t.Fatal("a file that is not Go read as a binary")
	}
}
