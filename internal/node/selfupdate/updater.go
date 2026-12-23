package selfupdate

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

const (
	// MaxDownload bounds a release file.
	MaxDownload = 300 << 20
	maxEnvelope = 64 << 10
)

// Updater checks for and installs releases of the running build.
type Updater struct {
	// Manifest is the signed manifest's URL.
	Manifest string
	Key      ed25519.PublicKey
	Client   *http.Client
	// Version names the running build to the server, as its User-Agent.
	Version string
	// Built is the running build's stamp; a build of 0 never updates.
	Built int64
	// Platform is GOOS-GOARCH.
	Platform string
	// Exe is the running executable, its links resolved.
	Exe string
	// MaxDownload bounds a release file; 0 is the package's MaxDownload.
	MaxDownload int64
	// Codesign checks a macOS app; nil is the codesign command's check.
	Codesign Codesign
	// Unpack unpacks a macOS app's zip into dir; nil uses ditto.
	Unpack func(ctx context.Context, zip, dir string) error
	// Trial, when set, starts the release's program exe on its own, once it
	// is downloaded and checked: one it fails is not installed.
	Trial func(ctx context.Context, exe string) error
	// Ready, when set, is called once a release has passed all that,
	// just before it takes the running build's place, after which the Node
	// restarts: what must end first ends there. resume undoes it when the
	// release does not take that place after all.
	Ready func(ctx context.Context) (resume func(), err error)
}

// Stage is how far an install got.
type Stage int

const (
	StageDownload Stage = iota + 1
	StageVerify
	StageTrial
	StageReplace
)

// StageError is an install's failure and the stage it failed at. What
// Ready refuses is no failure of the release, and has none.
type StageError struct {
	Stage Stage
	Err   error
}

func (e *StageError) Error() string { return e.Err.Error() }
func (e *StageError) Unwrap() error { return e.Err }

func at(stage Stage, err error) error {
	if err == nil {
		return nil
	}
	return &StageError{Stage: stage, Err: err}
}

// trial calls Trial, if set.
func (u *Updater) trial(ctx context.Context, exe string) error {
	if u.Trial == nil {
		return nil
	}
	return at(StageTrial, u.Trial(ctx, exe))
}

// ready calls Ready, if set, and gives what undoes it.
func (u *Updater) ready(ctx context.Context) (resume func(), err error) {
	if u.Ready == nil {
		return func() {}, nil
	}
	return u.Ready(ctx)
}

// Unsupported says why this build cannot install releases itself, or ""
// when it can.
func (u *Updater) Unsupported() string {
	if u.Built == 0 {
		return "this is a development build"
	}
	switch {
	case strings.HasPrefix(u.Platform, "darwin-"):
		if _, ok := bundleOf(u.Exe); !ok {
			return "the Node does not run from the Vandra app"
		}
		return ""
	case strings.HasPrefix(u.Platform, "linux-"), strings.HasPrefix(u.Platform, "windows-"):
		return ""
	}
	return "updates are not offered on this platform"
}

// Check returns the signed release for this platform (zero if absent).
// Only a newer release is eligible for installation.
func (u *Updater) Check(ctx context.Context) (r Release, ok bool, err error) {
	if u.Built == 0 {
		return Release{}, false, nil
	}
	// A cache between may hold a manifest since replaced or withdrawn,
	// its signature as good as the current one's.
	resp, err := u.get(ctx, u.Manifest, http.Header{"Cache-Control": {"no-cache"}})
	if err != nil {
		return Release{}, false, err
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxEnvelope+1))
	if err != nil {
		return Release{}, false, fmt.Errorf("read release manifest: %w", err)
	}
	if len(b) > maxEnvelope {
		return Release{}, false, errors.New("release manifest is too large")
	}
	r, ok, err = open(b, u.Key, u.Package())
	return r, ok && r.Built > u.Built, err
}

// Package is the manifest's key for this build: the Windows app's Node
// takes the app with it.
func (u *Updater) Package() string {
	if strings.HasPrefix(u.Platform, "windows-") {
		if _, ok := appBeside(u.Exe); ok {
			return u.Platform + "-app"
		}
	}
	return u.Platform
}

// Install downloads r, checks it and puts it in place of the running
// build, which keeps running until it is restarted.
func (u *Updater) Install(ctx context.Context, r Release) error {
	if why := u.Unsupported(); why != "" {
		return errors.New(why)
	}
	if r.File.Size > u.limit() {
		return at(StageDownload, fmt.Errorf("release file is larger than %d bytes", u.limit()))
	}
	if strings.HasPrefix(u.Platform, "darwin-") {
		bundle, _ := bundleOf(u.Exe)
		return u.installApp(ctx, r.File, bundle)
	}
	return u.installBinary(ctx, r.File)
}

func (u *Updater) get(ctx context.Context, url string, header http.Header) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	if header != nil {
		req.Header = header.Clone()
	}
	req.Header.Set("User-Agent", "vandra/"+u.Version)
	client := u.Client
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		_ = resp.Body.Close()
		return nil, fmt.Errorf("GET %s: %s", url, resp.Status)
	}
	return resp, nil
}

// workDir is a new directory beside path, on its volume, for a rename
// into path to be atomic.
func workDir(path string) (string, error) {
	return os.MkdirTemp(filepath.Dir(path), ".vandra-update-")
}
