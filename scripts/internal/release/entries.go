package release

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"strings"
)

// uniqueEntries refuses an archive naming a file twice: the binary checked
// would be the first of them, the one installed the last.
func uniqueEntries(archive string) error {
	names, err := entryNames(archive)
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, name := range names {
		// Windows and macOS extract names case-insensitively.
		clean := strings.ToLower(path.Clean("/" + strings.ReplaceAll(name, "\\", "/")))
		if seen[clean] {
			return fmt.Errorf("archive names %s twice", clean)
		}
		seen[clean] = true
	}
	return nil
}

func entryNames(archive string) ([]string, error) {
	var names []string
	switch {
	case strings.HasSuffix(archive, ".zip"):
		r, err := zip.OpenReader(archive)
		if err != nil {
			return nil, err
		}
		defer func() { _ = r.Close() }()
		for _, f := range r.File {
			names = append(names, f.Name)
		}
	case strings.HasSuffix(archive, ".tar.gz"):
		f, err := os.Open(archive)
		if err != nil {
			return nil, err
		}
		defer func() { _ = f.Close() }()
		z, err := gzip.NewReader(f)
		if err != nil {
			return nil, err
		}
		r := tar.NewReader(z)
		for {
			h, err := r.Next()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				return nil, err
			}
			names = append(names, h.Name)
		}
	default:
		out, err := exec.Command("7zz", "l", "-slt", archive).Output()
		if err != nil {
			return nil, fmt.Errorf("list %s: %w", archive, err)
		}
		return parseSLT(string(out))
	}
	return names, nil
}

// parseSLT reads the entries of 7zz l -slt: "Path = " lines after the
// dashes closing the archive's own description, which names the archive.
// A listing without the Node binary is refused: one read wrong would pass
// any installer as free of duplicates.
func parseSLT(out string) ([]string, error) {
	_, listing, ok := strings.Cut(out, "\n----------\n")
	if !ok {
		return nil, errors.New("installer listing has no entries")
	}
	var names []string
	node := false
	for line := range strings.Lines(listing) {
		if name, ok := strings.CutPrefix(strings.TrimRight(line, "\r\n"), "Path = "); ok {
			names = append(names, name)
			node = node || strings.EqualFold(strings.ReplaceAll(name, "\\", "/"), "bin/vandra.exe")
		}
	}
	if !node {
		return nil, errors.New("installer listing has no bin/vandra.exe")
	}
	return names, nil
}
