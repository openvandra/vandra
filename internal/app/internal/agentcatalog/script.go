package agentcatalog

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/openvandra/vandra/internal/apppb"
)

// The bounds of downloading a vendor's installer.
const (
	MaxScript     = 1 << 20
	ScriptTimeout = 30 * time.Second
)

// Script is a vendor's installer downloaded for one operation, alone in a
// directory only the Node's user can enter. Remove it once the operation
// ends, however it ends.
type Script struct {
	// Path is the installer, for "{script}".
	Path string
	dir  string
}

// Remove deletes the installer and its directory.
func (s *Script) Remove() error { return os.RemoveAll(s.dir) }

// DownloadScript downloads the installer of a recipe's method on goos, from
// the URL the catalog names and its hosts alone; client is nil for one of
// its own.
func DownloadScript(ctx context.Context, client *http.Client, goos, recipe string, method apppb.InstallMethod) (*Script, error) {
	r, ok := Lookup(goos, recipe)
	if !ok {
		return nil, fmt.Errorf("agentcatalog: no recipe %q", recipe)
	}
	for _, m := range r.Methods {
		if m.Method == method && m.Script != "" {
			return download(ctx, client, m.Script, m.ScriptHosts)
		}
	}
	return nil, fmt.Errorf("agentcatalog: %s has no installer for %v on %s", recipe, method, goos)
}

func download(ctx context.Context, client *http.Client, raw string, hosts []string) (*Script, error) {
	allowed := func(u *url.URL) bool {
		return u.Scheme == "https" && slices.Contains(hosts, strings.ToLower(u.Hostname()))
	}
	u, err := url.Parse(raw)
	if err != nil || !allowed(u) {
		return nil, errors.New("agentcatalog: the installer is not on its vendor's https hosts")
	}
	c := http.Client{Timeout: ScriptTimeout}
	if client != nil {
		c = *client
		c.Timeout = ScriptTimeout
	}
	c.Jar = nil
	c.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if !allowed(req.URL) {
			return errors.New("the installer redirected off its vendor's https hosts")
		}
		if len(via) >= 5 {
			return errors.New("the installer redirected too often")
		}
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, ScriptTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", userAgent)
	resp, err := c.Do(req)
	if err != nil {
		return nil, fmt.Errorf("downloading the installer: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("downloading the installer: %s", resp.Status)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, MaxScript+1))
	if err != nil {
		return nil, fmt.Errorf("downloading the installer: %w", err)
	}
	if len(body) > MaxScript {
		return nil, errors.New("the installer is too large")
	}
	dir, err := os.MkdirTemp("", "agent-installer-")
	if err != nil {
		return nil, err
	}
	// The name keeps its extension, which PowerShell's -File needs.
	s := &Script{Path: filepath.Join(dir, path.Base(u.Path)), dir: dir}
	if err := os.WriteFile(s.Path, body, 0o600); err != nil {
		_ = s.Remove()
		return nil, err
	}
	return s, nil
}
