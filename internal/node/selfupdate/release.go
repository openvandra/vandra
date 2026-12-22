// Package selfupdate finds a signed release newer than the running build
// and puts it in place of the running one: the macOS app bundle the Node
// runs from, or the Linux executable.
package selfupdate

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
)

// ReleaseKey is the Ed25519 public key releases are signed with.
const ReleaseKey = "YtP+sZASaw5vhUq8ABtAP1T6NtMGz/m0w1T2v+EQzw8="

// ManifestURL is where the stable channel's signed manifest is
// published, as the latest release's asset.
const ManifestURL = "https://github.com/Bowl42/vandra-releases/releases/latest/download/stable.json"

const (
	maxVersion = 64
	maxURL     = 2048
	maxFiles   = 32
)

// PublicKey is ReleaseKey decoded.
func PublicKey() ed25519.PublicKey {
	b, err := base64.StdEncoding.DecodeString(ReleaseKey)
	if err != nil || len(b) != ed25519.PublicKeySize {
		panic("selfupdate: malformed release key")
	}
	return b
}

// Release is a build published for one platform.
type Release struct {
	Version  string
	Required bool
	// Built is when the build was committed, in unix seconds.
	Built int64
	// Notes is where the release is described.
	Notes string
	File  File
}

// File is a release's download for one platform.
type File struct {
	URL    string `json:"url"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

type envelope struct {
	Manifest  string `json:"manifest"`
	Signature string `json:"signature"`
}

type manifest struct {
	Version  string          `json:"version"`
	Required bool            `json:"required,omitempty"`
	Built    int64           `json:"built"`
	Notes    string          `json:"notes"`
	Files    map[string]File `json:"files"`
}

// open checks the envelope's signature with key and returns the manifest's
// release for platform, a GOOS-GOARCH pair; ok is false when it has none.
func open(b []byte, key ed25519.PublicKey, platform string) (r Release, ok bool, err error) {
	var env envelope
	if err := json.Unmarshal(b, &env); err != nil {
		return Release{}, false, fmt.Errorf("malformed release envelope: %w", err)
	}
	signed, err := base64.StdEncoding.DecodeString(env.Manifest)
	if err != nil {
		return Release{}, false, errors.New("malformed release manifest encoding")
	}
	sig, err := base64.StdEncoding.DecodeString(env.Signature)
	if err != nil || !ed25519.Verify(key, signed, sig) {
		return Release{}, false, errors.New("release manifest signature does not verify")
	}
	var m manifest
	if err := json.Unmarshal(signed, &m); err != nil {
		return Release{}, false, fmt.Errorf("malformed release manifest: %w", err)
	}
	if m.Version == "" || len(m.Version) > maxVersion || m.Built <= 0 || len(m.Files) > maxFiles {
		return Release{}, false, errors.New("release manifest is incomplete")
	}
	if m.Notes != "" && !webURL(m.Notes, "http", "https") {
		return Release{}, false, errors.New("release notes are not a web address")
	}
	f, ok := m.Files[platform]
	if !ok {
		return Release{}, false, nil
	}
	if !webURL(f.URL, "https") || f.Size <= 0 {
		return Release{}, false, errors.New("release file for " + platform + " is incomplete")
	}
	if sum, err := hex.DecodeString(f.SHA256); err != nil || len(sum) != 32 {
		return Release{}, false, errors.New("release file for " + platform + " has a malformed sha256")
	}
	f.SHA256 = strings.ToLower(f.SHA256)
	return Release{Version: m.Version, Built: m.Built, Notes: m.Notes, Required: m.Required, File: f}, true, nil
}

func webURL(s string, schemes ...string) bool {
	if len(s) > maxURL {
		return false
	}
	u, err := url.Parse(s)
	if err != nil || u.Host == "" {
		return false
	}
	for _, scheme := range schemes {
		if u.Scheme == scheme {
			return true
		}
	}
	return false
}
