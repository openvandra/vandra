// Command releasesign writes a release's signed update manifest: the
// release's files by platform, with their sizes and SHA-256 digests,
// signed with the release key whose public half every Node carries.
//
//	releasesign -version V -built N -notes URL -base URL PLATFORM=FILE... < seed > stable.json
//
// The key's 32-byte Ed25519 seed, in base64, comes on stdin, never on the
// command line. A file's URL is base followed by its name.
package main

import (
	"bufio"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

type file struct {
	URL    string `json:"url"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

type manifest struct {
	Version  string          `json:"version"`
	Required bool            `json:"required,omitempty"`
	Built    int64           `json:"built"`
	Notes    string          `json:"notes"`
	Files    map[string]file `json:"files"`
}

type envelope struct {
	Manifest  string `json:"manifest"`
	Signature string `json:"signature"`
}

func main() {
	required := flag.Bool("required", false, "install automatically on Nodes with automatic checks enabled")
	version := flag.String("version", "", "the release's version, as 0.1.0")
	built := flag.Int64("built", 0, "the release's build stamp, its commit's time in unix seconds")
	notes := flag.String("notes", "", "the release notes' URL")
	base := flag.String("base", "", "the URL the files' names are appended to")
	flag.Parse()
	if *version == "" || *built <= 0 || *base == "" || flag.NArg() == 0 {
		flag.Usage()
		os.Exit(2)
	}
	if err := run(*version, *built, *notes, *base, *required, flag.Args()); err != nil {
		fmt.Fprintln(os.Stderr, "releasesign:", err)
		os.Exit(1)
	}
}

func run(version string, built int64, notes, base string, required bool, args []string) error {
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil && err != io.EOF {
		return err
	}
	seed, err := base64.StdEncoding.DecodeString(strings.TrimSpace(line))
	if err != nil || len(seed) != ed25519.SeedSize {
		return fmt.Errorf("stdin holds no Ed25519 seed in base64")
	}
	key := ed25519.NewKeyFromSeed(seed)

	m := manifest{Required: required, Version: version, Built: built, Notes: notes, Files: map[string]file{}}
	for _, arg := range args {
		platform, path, ok := strings.Cut(arg, "=")
		if !ok || platform == "" {
			return fmt.Errorf("%q is not PLATFORM=FILE", arg)
		}
		f, err := describe(path)
		if err != nil {
			return err
		}
		f.URL = base + filepath.Base(path)
		m.Files[platform] = f
	}
	body, err := json.Marshal(m)
	if err != nil {
		return err
	}
	out, err := json.MarshalIndent(envelope{
		Manifest:  base64.StdEncoding.EncodeToString(body),
		Signature: base64.StdEncoding.EncodeToString(ed25519.Sign(key, body)),
	}, "", "  ")
	if err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "releasesign: signed with public key %s\n", base64.StdEncoding.EncodeToString(key.Public().(ed25519.PublicKey)))
	_, err = fmt.Println(string(out))
	return err
}

func describe(path string) (file, error) {
	f, err := os.Open(path)
	if err != nil {
		return file{}, err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return file{}, err
	}
	return file{SHA256: hex.EncodeToString(h.Sum(nil)), Size: n}, nil
}
