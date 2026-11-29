package browser

import (
	"archive/zip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

const (
	// index lists Chrome for Testing's builds, Google's Chrome made to be
	// driven by programs.
	index = "https://googlechromelabs.github.io/chrome-for-testing/last-known-good-versions-with-downloads.json"
	// maxArchive bounds the download; a build is about 170 MB.
	maxArchive = 600 << 20
	// maxIndex bounds the index.
	maxIndex = 1 << 20
)

// platform is Chrome for Testing's name for this machine, if it builds
// for it.
func platform(goos, goarch string) (string, bool) {
	switch goos + "/" + goarch {
	case "darwin/arm64":
		return "mac-arm64", true
	case "darwin/amd64":
		return "mac-x64", true
	case "linux/amd64":
		return "linux64", true
	case "linux/arm64":
		return "linux-arm64", true
	case "windows/amd64":
		return "win64", true
	case "windows/386":
		return "win32", true
	}
	return "", false
}

// Download fetches Chrome for Testing into dir, for Find to take, and
// returns its version.
func Download(ctx context.Context, client *http.Client, dir string) (string, error) {
	plat, ok := platform(runtime.GOOS, runtime.GOARCH)
	if !ok {
		return "", errors.ErrUnsupported
	}
	version, url, err := latest(ctx, client, plat)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	archive, err := os.CreateTemp(dir, "chrome-*.zip")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.Remove(archive.Name()) }()
	defer func() { _ = archive.Close() }()
	if err := fetch(ctx, client, url, archive, maxArchive); err != nil {
		return "", err
	}
	staged, err := os.MkdirTemp(dir, "chrome-*")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.RemoveAll(staged) }()
	if err := unzip(archive, staged); err != nil {
		return "", err
	}
	// The archive holds one folder, chrome-<platform>.
	final := filepath.Join(dir, "chrome")
	if err := os.RemoveAll(final); err != nil {
		return "", err
	}
	if err := os.Rename(filepath.Join(staged, "chrome-"+plat), final); err != nil {
		return "", err
	}
	return version, nil
}

func latest(ctx context.Context, client *http.Client, plat string) (version, url string, err error) {
	var body strings.Builder
	if err := fetch(ctx, client, index, &body, maxIndex); err != nil {
		return "", "", err
	}
	var idx struct {
		Channels map[string]struct {
			Version   string `json:"version"`
			Downloads map[string][]struct {
				Platform string `json:"platform"`
				URL      string `json:"url"`
			} `json:"downloads"`
		} `json:"channels"`
	}
	if err := json.Unmarshal([]byte(body.String()), &idx); err != nil {
		return "", "", err
	}
	stable := idx.Channels["Stable"]
	for _, d := range stable.Downloads["chrome"] {
		if d.Platform == plat && strings.HasPrefix(d.URL, "https://") {
			return stable.Version, d.URL, nil
		}
	}
	return "", "", fmt.Errorf("browser: no Chrome for Testing for %s", plat)
}

func fetch(ctx context.Context, client *http.Client, url string, w io.Writer, limit int64) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	res, err := client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("browser: %s answered %s", url, res.Status)
	}
	n, err := io.Copy(w, io.LimitReader(res.Body, limit+1))
	if err == nil && n > limit {
		err = fmt.Errorf("browser: %s is larger than %d bytes", url, limit)
	}
	return err
}

// unzip extracts f into dir, keeping modes and symbolic links, which a
// macOS application's frameworks need; nothing may land outside dir.
func unzip(f *os.File, dir string) error {
	st, err := f.Stat()
	if err != nil {
		return err
	}
	zr, err := zip.NewReader(f, st.Size())
	if err != nil {
		return err
	}
	for _, e := range zr.File {
		target := filepath.Join(dir, filepath.FromSlash(e.Name))
		if !within(dir, target) {
			return fmt.Errorf("browser: archive entry %q escapes", e.Name)
		}
		mode := e.Mode()
		switch {
		case mode.IsDir():
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
		case mode&os.ModeSymlink != 0:
			link, err := readAll(e, 4096)
			if err != nil {
				return err
			}
			dest := filepath.Join(filepath.Dir(target), filepath.FromSlash(string(link)))
			if filepath.IsAbs(string(link)) || !within(dir, dest) {
				return fmt.Errorf("browser: archive link %q escapes", e.Name)
			}
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			if err := os.Symlink(string(link), target); err != nil {
				return err
			}
		default:
			if err := extract(e, target, mode.Perm()|0o600); err != nil {
				return err
			}
		}
	}
	return nil
}

func within(dir, path string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func readAll(e *zip.File, limit int64) ([]byte, error) {
	rc, err := e.Open()
	if err != nil {
		return nil, err
	}
	defer func() { _ = rc.Close() }()
	return io.ReadAll(io.LimitReader(rc, limit))
}

func extract(e *zip.File, target string, perm os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	rc, err := e.Open()
	if err != nil {
		return err
	}
	defer func() { _ = rc.Close() }()
	out, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, perm)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, io.LimitReader(rc, maxArchive)); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}
