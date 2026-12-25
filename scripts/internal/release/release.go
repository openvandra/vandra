// Package release checks every upload against the accepted source and signed manifest.
package release

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/openvandra/vandra/internal/node/selfupdate"
	"github.com/openvandra/vandra/scripts/internal/gates"
)

var platforms = map[string]string{
	"darwin-arm64": "Vandra.app.zip", "android": "Vandra.apk",
	"linux-amd64": "vandra-linux-amd64.tar.gz", "linux-arm64": "vandra-linux-arm64.tar.gz",
	"windows-amd64": "vandra-windows-amd64.zip", "windows-arm64": "vandra-windows-arm64.zip",
	"windows-amd64-app": "vandra-app-windows-amd64.zip", "windows-arm64-app": "vandra-app-windows-arm64.zip",
}

const domain = "vandra-release-attest-v1\n"

var revision = regexp.MustCompile("^[a-f0-9]{40}$")

func statement(source, sums []byte) []byte {
	return bytes.Join([][]byte{[]byte(domain), source, []byte("\n"), sums}, nil)
}

func checkSource(b []byte, version string, building bool) (gates.Source, error) {
	var s gates.Source
	if json.Unmarshal(b, &s) != nil || s.Version != version || !revision.MatchString(s.Commit) {
		return s, errors.New("invalid release source")
	}
	if building {
		for _, ref := range []string{"HEAD", "origin/main"} {
			head, err := gates.Git("rev-parse", ref)
			if err != nil || strings.TrimSpace(string(head)) != s.Commit {
				return s, errors.New("build requires HEAD at origin/main")
			}
		}
	} else if _, err := gates.Git("merge-base", "--is-ancestor", s.Commit, "origin/main"); err != nil {
		return s, errors.New("release commit is outside main")
	}
	want, err := gates.Check(s.Commit, version)
	if err != nil {
		return s, err
	}
	if want != s {
		return s, errors.New("source does not match accepted tree")
	}
	return s, nil
}

func manifest(b []byte, key ed25519.PublicKey, version, base string, files map[string]selfupdate.File) error {
	var env struct{ Manifest, Signature []byte }
	if json.Unmarshal(b, &env) != nil || !ed25519.Verify(key, env.Manifest, env.Signature) {
		return errors.New("invalid stable signature")
	}
	var m struct {
		Version string
		Built   int64
		Files   map[string]selfupdate.File
	}
	if json.Unmarshal(env.Manifest, &m) != nil || m.Version != version || m.Built <= 0 || len(m.Files) != len(platforms) {
		return errors.New("invalid stable manifest")
	}
	for platform, name := range platforms {
		want := files[name]
		want.URL = base + name
		if m.Files[platform] != want {
			return fmt.Errorf("invalid manifest entry %s", platform)
		}
	}
	return nil
}

func describe(path string) (selfupdate.File, error) {
	var out selfupdate.File
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return out, fmt.Errorf("missing regular asset %s", filepath.Base(path))
	}
	f, err := os.Open(path)
	if err != nil {
		return out, err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	out.Size, err = io.Copy(h, f)
	out.SHA256 = hex.EncodeToString(h.Sum(nil))
	return out, err
}

func assets(dir string, final, prepare bool) ([]string, []byte, map[string]selfupdate.File, error) {
	names := []string{"SOURCE", "Vandra.dmg", "Vandra-Setup-amd64.exe", "Vandra-Setup-arm64.exe"}
	for _, name := range platforms {
		names = append(names, name)
	}
	if !prepare {
		names = append(names, "stable.json")
	}
	slices.Sort(names)
	expected := slices.Clone(names)
	if !prepare {
		expected = append(expected, "NOTES.md", "SHA256SUMS")
	}
	if final {
		expected = append(expected, "RELEASE.sig")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, nil, nil, err
	}
	if len(entries) != len(expected) {
		return nil, nil, nil, errors.New("unexpected release asset count")
	}
	for _, entry := range entries {
		if !entry.Type().IsRegular() || !slices.Contains(expected, entry.Name()) {
			return nil, nil, nil, fmt.Errorf("unexpected release entry %s", entry.Name())
		}
	}
	files := map[string]selfupdate.File{}
	var sums bytes.Buffer
	for _, name := range names {
		f, err := describe(filepath.Join(dir, name))
		if err != nil {
			return nil, nil, nil, err
		}
		files[name] = f
		fmt.Fprintf(&sums, "%s  %s\n", f.SHA256, name)
	}
	return expected, sums.Bytes(), files, nil
}

// Check runs before manifest signing, before release signing and again at publish.
func Check(dir, version, repo, stage string) ([]string, []byte, error) {
	prepare, final := stage == "prepare", stage == "publish"
	if final && strings.HasSuffix(version, "-test") {
		// Nodes would take a test build as the latest release.
		return nil, nil, errors.New("test builds are never published")
	}
	read := func(name string) ([]byte, error) { return os.ReadFile(filepath.Join(dir, name)) }
	src, err := read("SOURCE")
	if err != nil {
		return nil, nil, err
	}
	key := selfupdate.PublicKey()
	var signed []byte
	if !prepare {
		sums, err := read("SHA256SUMS")
		if err != nil {
			return nil, nil, err
		}
		signed = statement(src, sums)
		if final {
			b, err := read("RELEASE.sig")
			sig, decodeErr := base64.StdEncoding.DecodeString(strings.TrimSpace(string(b)))
			if err != nil || decodeErr != nil || !ed25519.Verify(key, signed, sig) {
				return nil, nil, errors.New("invalid release signature")
			}
		}
	}
	source, err := checkSource(src, version, !final)
	if err != nil {
		return nil, nil, err
	}
	names, computed, files, err := assets(dir, final, prepare)
	if err != nil {
		return nil, nil, err
	}
	if !prepare {
		if !bytes.Equal(signed, statement(src, computed)) {
			return nil, nil, errors.New("release checksums mismatch")
		}
		b, err := read("stable.json")
		if err != nil {
			return nil, nil, err
		}
		if err = manifest(b, key, version, "https://github.com/"+repo+"/releases/download/v"+version+"/", files); err != nil {
			return nil, nil, err
		}
	}
	if err = checkBinaries(dir, source.Commit); err != nil {
		return nil, nil, err
	}
	return names, statement(src, computed), nil
}
