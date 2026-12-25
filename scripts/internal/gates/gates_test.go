package gates

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/openvandra/vandra/internal/node/selfupdate"
)

func TestAcceptance(t *testing.T) {
	t.Chdir(t.TempDir())
	git := func(args ...string) {
		t.Helper()
		if _, err := Git(args...); err != nil {
			t.Fatal(err)
		}
	}
	git("init", "-q")
	write := func(path, body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		git("add", path)
		git("-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "-c", "commit.gpgsign=false", "commit", "-qm", "fixture")
	}
	expect := func(ok bool) {
		t.Helper()
		if _, err := Check("HEAD", ""); (err == nil) != ok {
			t.Fatalf("expected success %t, got %v", ok, err)
		}
	}
	const code = "package exit\nconst exitProtectionEnabled = "
	write(switchDir+"/protection.go", code+"false")
	expect(true)
	write(switchDir+"/protection.go", code+"true")
	expect(false)
	src, _, err := Inspect("HEAD", "")
	if err != nil {
		t.Fatal(err)
	}
	e := Evidence{src.Digest, true, Platforms, map[string]string{"claude": "2.1.318", "codex": "0.163.0"}, map[string]string{}, "private-approval"}
	for _, id := range Required {
		e.Passed[id] = "private-run-" + id
	}
	b, _ := json.Marshal(e)
	record, err := Generate("HEAD", bytes.NewReader(b))
	if err != nil || bytes.Contains(record, []byte("private-")) {
		t.Fatal("invalid record", err)
	}
	write(Path, string(record))
	expect(false)
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	releaseKey = func() ed25519.PublicKey { return public }
	t.Cleanup(func() { releaseKey = selfupdate.PublicKey })
	sign := func(b []byte) string {
		return base64.StdEncoding.EncodeToString(ed25519.Sign(private, AcceptanceStatement(b))) + "\n"
	}
	_, other, _ := ed25519.GenerateKey(rand.Reader)
	write(SignaturePath, base64.StdEncoding.EncodeToString(ed25519.Sign(other, AcceptanceStatement(record)))+"\n")
	expect(false)
	write(SignaturePath, sign(record))
	expect(true)
	// One byte of the record changed, still a valid record, under the old signature.
	altered := bytes.Clone(record)
	i := bytes.Index(altered, []byte(`"approved_by": "`)) + len(`"approved_by": "`)
	altered[i] = map[bool]byte{true: '1', false: '0'}[altered[i] == '0']
	write(Path, string(altered))
	expect(false)
	git("reset", "--hard", "HEAD^")
	expect(true)
	write("readme.md", "information")
	expect(true)
	write("docs/notes.md", "information")
	expect(false)
	git("reset", "--hard", "HEAD^")
	write("LICENSE", "license")
	expect(true)
	for _, p := range []string{"internal/bridge/a", "internal/node/a", "Makefile", "apps/a", "scripts/internal/gates/gates.go", "nested/readme.md"} {
		write(p, "different")
		expect(false)
		git("reset", "--hard", "HEAD^")
	}
	write(Path, string(bytes.Replace(record, []byte("true"), []byte("false"), 1)))
	expect(false)
	git("reset", "--hard", "HEAD^")
	for _, directive := range []string{
		"//go:embed\t\"ABOUT.md\"\nvar text string\n",
		"var (\n\t//go:embed ABOUT.md\n\ttext string\n)\n",
		"func f() {}\n\n  //go:embed  ABOUT.*\nvar text string\n",
	} {
		write("ABOUT.md", "information "+directive)
		expect(true)
		write("doc.go", "package doc\n\nimport _ \"embed\"\n\n"+directive)
		expect(false)
		git("reset", "--hard", "HEAD~2")
		expect(true)
	}
	var r Record
	if err = json.Unmarshal(record, &r); err != nil {
		t.Fatal(err)
	}
	delete(r.Tests, "12")
	b, _ = json.MarshalIndent(r, "", "  ")
	write(Path, string(b))
	expect(false)
	write(switchDir+"/protection.go", code+"false")
	write("scripts/build.sh", "go build -buildvcs=false")
	expect(false)
}

func TestSwitchCannotBeBypassed(t *testing.T) {
	const off = "package exit\n\nconst exitProtectionEnabled = false\n"
	for name, files := range map[string]map[string]string{
		"build ignore and another file": {"protection.go": "//go:build ignore\n\n" + off, "protection_on.go": "package exit\n\nconst exitProtectionEnabled = true\n"},
		"false redeclared":              {"protection.go": off, "names.go": "package exit\n\nconst false = true\n"},
		"true redeclared":               {"protection.go": off, "names.go": "package exit\n\nvar true = 1 == 2\n"},
		"switch as a variable":          {"protection.go": "package exit\n\nvar exitProtectionEnabled = false\n"},
		"switch on one platform":        {"protection_linux.go": off},
		"switch declared twice":         {"protection.go": off, "other.go": off},
		"computed switch":               {"protection.go": "package exit\n\nconst exitProtectionEnabled = !false\n"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			if _, err := Git("init", "-q"); err != nil {
				t.Fatal(err)
			}
			for path, body := range files {
				p := filepath.Join(switchDir, path)
				if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, []byte(body), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := Git("add", "."); err != nil {
				t.Fatal(err)
			}
			if _, err := Git("-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "-c", "commit.gpgsign=false", "commit", "-qm", "fixture"); err != nil {
				t.Fatal(err)
			}
			if _, err := Check("HEAD", ""); err == nil {
				t.Fatal("bypass accepted")
			}
		})
	}
}

func TestNoVCSSpellings(t *testing.T) {
	for _, flag := range []string{"-buildvcs=false", "--buildvcs=0", "-buildvcs=F", "-buildvcs='FALSE'", `-buildvcs="False"`, "-buildvcs=f"} {
		if !noVCS.MatchString("go build " + flag + " ./cmd/vandra") {
			t.Errorf("missed %s", flag)
		}
	}
	for _, flag := range []string{"-buildvcs=true", "-buildvcs=auto", "-buildvcs", "-buildvcs false"} {
		if noVCS.MatchString("go build " + flag + " ./cmd/vandra") {
			t.Errorf("matched %s", flag)
		}
	}
}
