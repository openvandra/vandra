package app

import (
	"cmp"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// cloudflareToken is the Network's Cloudflare token as this Node holds it:
// the token to deploy, update or delete the relay Worker, and where the
// Worker is; or, if Removed, when a device disconnected it, so that an
// older copy does not bring it back. The Network's Nodes share it among
// themselves. It stays in a file only the Node's user can read, and is
// never sent to a device, logged or put in an error.
type cloudflareToken struct {
	Token   string `json:"token,omitempty"`
	Account string `json:"account,omitempty"`
	Script  string `json:"script,omitempty"`
	// Zone and Host are where the Worker answers besides workers.dev: Host
	// in the account's zone whose id is Zone; empty for workers.dev alone.
	Zone      string `json:"zone,omitempty"`
	Host      string `json:"host,omitempty"`
	ChangedMs int64  `json:"changed_ms,omitempty"`
	Removed   bool   `json:"removed,omitempty"`
}

const maxCloudflareFile = 4096

// live tells whether c is a token to act with.
func (c cloudflareToken) live() bool { return c.Token != "" && !c.Removed }

func (c cloudflareToken) valid() bool {
	if c.ChangedMs < 0 {
		return false
	}
	if c.Removed {
		return c.Token == "" && c.Account == "" && c.Script == "" && c.Zone == "" && c.Host == ""
	}
	return validCloudflareToken(c.Token) && cloudflareAccount.MatchString(c.Account) && cloudflareScript.MatchString(c.Script) && validCloudflarePlace(c.Zone, c.Host)
}

// cloudflareNewer tells whether x replaces y: the later change, at a tie a
// removal, then the larger token, so that every Node settles on one.
func cloudflareNewer(x, y cloudflareToken) bool {
	if x.ChangedMs != y.ChangedMs {
		return x.ChangedMs > y.ChangedMs
	}
	if x.Removed != y.Removed {
		return x.Removed
	}
	return cmp.Or(strings.Compare(x.Token, y.Token), strings.Compare(x.Account, y.Account), strings.Compare(x.Script, y.Script),
		strings.Compare(x.Zone, y.Zone), strings.Compare(x.Host, y.Host)) > 0
}

// loadCloudflareToken reads the kept token or removal; a file missing,
// unreadable or malformed holds neither.
func loadCloudflareToken(path string) cloudflareToken {
	f, err := os.Open(path)
	if err != nil {
		return cloudflareToken{}
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, maxCloudflareFile+1))
	var held cloudflareToken
	if err != nil || len(b) > maxCloudflareFile || json.Unmarshal(b, &held) != nil || !held.valid() {
		return cloudflareToken{}
	}
	return held
}

func saveCloudflareToken(path string, held cloudflareToken) error {
	b, err := json.Marshal(held)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".cloudflare-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(b); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// validCloudflarePlace tells whether host, if any, is a lowercase host
// name in the zone whose id is zone; without host, zone is empty too.
func validCloudflarePlace(zone, host string) bool {
	if host == "" {
		return zone == ""
	}
	labels := strings.Split(host, ".")
	if !cloudflareAccount.MatchString(zone) || len(host) > 253 || len(labels) < 2 {
		return false
	}
	// A host's labels are as a script's name.
	for _, l := range labels {
		if !cloudflareScript.MatchString(l) {
			return false
		}
	}
	return true
}

// validCloudflareToken bounds a token to printable ASCII without spaces.
func validCloudflareToken(token string) bool {
	if token == "" || len(token) > 256 {
		return false
	}
	for i := range len(token) {
		if token[i] < 0x21 || token[i] > 0x7e {
			return false
		}
	}
	return true
}
