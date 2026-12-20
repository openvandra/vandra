// Package gates binds Exit acceptance to the exact source inputs of a release.
package gates

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"slices"
	"strings"
)

const Path = "gates/exit-protection.json"

type Source struct {
	Version string `json:"version"`
	Commit  string `json:"commit"`
	Tree    string `json:"tree"`
	Digest  string `json:"inputs_digest"`
	Record  string `json:"gate_record_sha256"`
}

func Git(args ...string) ([]byte, error) {
	b, err := exec.Command("git", args...).Output()
	if err != nil {
		return nil, fmt.Errorf("git %s: %w", args[0], err)
	}
	return b, nil
}
func Sum(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

func Inspect(commit, version string) (Source, bool, error) {
	var src Source
	b, err := Git("rev-parse", "--verify", "--end-of-options", commit+"^{commit}")
	if err != nil {
		return src, false, err
	}
	src.Commit = strings.TrimSpace(string(b))
	src.Version = version
	tree, err := Git("rev-parse", src.Commit+"^{tree}")
	if err != nil {
		return src, false, err
	}
	src.Tree = strings.TrimSpace(string(tree))
	on, err := enabled(src.Commit)
	if err != nil {
		return src, false, err
	}
	entries, err := Git("ls-tree", "-rz", src.Commit)
	if err != nil {
		return src, on, err
	}
	var paths, excludedPaths []string
	objects := map[string]string{}
	for _, entry := range strings.Split(string(entries), "\x00") {
		if entry == "" {
			continue
		}
		meta, path, ok := strings.Cut(entry, "\t")
		if !ok {
			return src, on, errors.New("invalid tree entry")
		}
		// docs/ is private and never committed: a tree holding it is
		// refused rather than left out of the digest, where code could
		// import it unaccepted.
		if strings.HasPrefix(path, "docs/") {
			return src, on, errors.New("the tree holds docs/")
		}
		if excluded(path) {
			excludedPaths = append(excludedPaths, path)
			continue
		}
		if path == "Makefile" || strings.HasPrefix(path, "scripts/") && strings.HasSuffix(path, ".sh") {
			script, err := Git("show", src.Commit+":"+path)
			if err != nil {
				return src, on, err
			}
			if noVCS.Match(script) {
				return src, on, fmt.Errorf("%s disables VCS stamping", path)
			}
		}
		paths = append(paths, path)
		objects[path] = meta
	}
	if err = checkEmbeds(src.Commit, excludedPaths); err != nil {
		return src, on, err
	}
	slices.Sort(paths)
	h := sha256.New()
	for _, p := range paths {
		_, _ = fmt.Fprintf(h, "%s\t%s\x00", objects[p], p)
	}
	src.Digest = hex.EncodeToString(h.Sum(nil))
	return src, on, nil
}

func Check(commit, version string) (Source, error) {
	src, on, err := Inspect(commit, version)
	if err != nil || !on {
		return src, err
	}
	b, err := Git("show", src.Commit+":"+Path)
	if err != nil {
		return src, errors.New("an Exit acceptance record is required")
	}
	if err = Validate(src.Digest, b); err != nil {
		return src, err
	}
	sig, err := Git("show", src.Commit+":"+SignaturePath)
	if err != nil {
		return src, errors.New("an Exit acceptance signature is required")
	}
	if err = verifyAcceptance(b, sig); err != nil {
		return src, err
	}
	src.Record = Sum(b)
	return src, nil
}

type Record struct {
	Digest    string            `json:"inputs_digest"`
	Enabled   bool              `json:"exit_protection_enabled"`
	Platforms []string          `json:"platforms"`
	Versions  map[string]string `json:"cli_versions"`
	Tests     map[string]string `json:"tests"`
	Approval  string            `json:"approved_by"`
}

var Required = []string{"1", "2", "3", "4", "5", "6", "7", "8", "9", "10", "12", "15"}
var Platforms = []string{"docker-a", "docker-b", "linux-hosted", "macos-hosted"}
var hash = regexp.MustCompile("^[a-f0-9]{64}$")

// noVCS is a go flag turning VCS stamping off, in any spelling strconv
// reads as false. Only the Makefile and scripts/*.sh build what releases
// ship; Docker images are outside the release gate and its source checks
// (their Dockerfiles build without VCS stamps), and would need checks of
// their own before ever being published.
var noVCS = regexp.MustCompile(`-?-buildvcs=["']?(false|False|FALSE|f|F|0)\b`)
var versionNumber = regexp.MustCompile("^[0-9]+[.][0-9]+[.][0-9]+$")

// Validate checks b is the generated record of an accepted tree with digest.
func Validate(digest string, b []byte) error {
	var r Record
	if json.Unmarshal(b, &r) != nil || !r.Enabled || r.Digest != digest || !hash.MatchString(r.Approval) || len(r.Tests) != len(Required) || len(r.Versions) != 2 || !versionNumber.MatchString(r.Versions["claude"]) || !versionNumber.MatchString(r.Versions["codex"]) {
		return errors.New("invalid or stale Exit acceptance")
	}
	canonical, err := json.MarshalIndent(r, "", "  ")
	if err != nil || !bytes.Equal(bytes.TrimSpace(b), canonical) {
		return errors.New("use the generated acceptance record")
	}
	slices.Sort(r.Platforms)
	if !slices.Equal(r.Platforms, Platforms) {
		return errors.New("missing acceptance platform")
	}
	for _, id := range Required {
		if !hash.MatchString(r.Tests[id]) {
			return fmt.Errorf("missing passing test %s", id)
		}
	}
	return nil
}
