package plugin

import (
	"fmt"
	"strings"
)

// platforms are the os-arch pairs a package may carry.
var platforms = map[string]bool{
	"darwin-arm64": true, "darwin-amd64": true,
	"linux-amd64": true, "linux-arm64": true,
	"windows-amd64": true, "windows-arm64": true,
}

// fixedFiles are a package's own metadata, never listed in files.
var fixedFiles = map[string]bool{"vandra-plugin.json": true, "signature": true}

const (
	maxPathLen  = 255
	maxFiles    = 2048
	digestBytes = 32
)

// checkPath refuses a file path that could name anything but one regular
// file inside the package: absolute, with "." or ".." segments, empty
// segments, backslashes or control characters. Links are refused when the
// package is extracted; a manifest cannot say what a path is.
func checkPath(p string) error {
	if p == "" || len(p) > maxPathLen {
		return fmt.Errorf("path %q: empty or too long", p)
	}
	if p[0] == '/' || strings.Contains(p, `\`) || strings.Contains(p, ":") {
		return fmt.Errorf("path %q: not a relative slash-separated path", p)
	}
	for _, r := range p {
		if r < 0x20 || r == 0x7f {
			return fmt.Errorf("path %q: control character", p)
		}
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return fmt.Errorf("path %q: empty, . or .. segment", p)
		}
	}
	return nil
}

// folded is the form two paths are compared in: case-insensitive file
// systems would extract two paths differing only in case to one file.
func folded(p string) string { return strings.ToLower(p) }

func validDigest(d string) bool {
	if len(d) != 2*digestBytes {
		return false
	}
	for i := 0; i < len(d); i++ {
		c := d[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// checkFiles checks the file list and that every run path is listed and
// inside its own platform's directory.
func checkFiles(files map[string]string, run map[string]Run) error {
	if len(files) > maxFiles {
		return fmt.Errorf("files: at most %d", maxFiles)
	}
	seen := make(map[string]string, len(files))
	for p, d := range files {
		if err := checkPath(p); err != nil {
			return fmt.Errorf("files: %w", err)
		}
		f := folded(p)
		if fixedFiles[f] {
			return fmt.Errorf("files: %q is the package's own metadata", p)
		}
		if other, dup := seen[f]; dup {
			return fmt.Errorf("files: %q and %q are the same path", p, other)
		}
		seen[f] = p
		if !validDigest(d) {
			return fmt.Errorf("files: %q: digest must be 64 lowercase hex characters", p)
		}
	}
	for platform, r := range run {
		if !platforms[platform] {
			return fmt.Errorf("run: unknown platform %q", platform)
		}
		if err := checkPath(r.Path); err != nil {
			return fmt.Errorf("run %s: %w", platform, err)
		}
		if _, ok := files[r.Path]; !ok {
			return fmt.Errorf("run %s: %q is not in files", platform, r.Path)
		}
		if !strings.HasPrefix(r.Path, platform+"/") {
			return fmt.Errorf("run %s: %q is outside %s/", platform, r.Path, platform)
		}
	}
	return nil
}
