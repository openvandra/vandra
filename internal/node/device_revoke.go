package node

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/openvandra/keywire/go"
)

var errDeviceNotFound = errors.New("no device matches")

// revoke removes the one device whose key starts with prefix, closes its
// connections and returns its key.
func (d *devices) revoke(prefix string) (string, error) {
	if len(prefix) < 4 || len(prefix) > 64 {
		return "", errors.New("key prefix must be 4 to 64 hex characters")
	}
	prefix = strings.ToLower(prefix)
	for _, c := range prefix {
		if !strings.ContainsRune("0123456789abcdef", c) {
			return "", errors.New("key prefix must contain only hex characters")
		}
	}
	changed := false
	defer func() {
		if changed {
			d.changed()
		}
	}()
	d.appMu.Lock()
	defer d.appMu.Unlock()
	d.mu.Lock()
	defer d.mu.Unlock()
	var key keywire.Key
	matches := 0
	for _, member := range d.roster.Members() {
		if strings.HasPrefix(member.Key.String(), prefix) {
			key = member.Key
			matches++
		}
	}
	if matches == 0 {
		return "", fmt.Errorf("%w %s", errDeviceNotFound, prefix)
	}
	if matches > 1 {
		return "", fmt.Errorf("prefix %s matches %d devices", prefix, matches)
	}
	isApp := key == d.app
	var backup string
	if isApp {
		var err error
		backup, err = d.moveAppKey()
		if err != nil {
			return "", err
		}
	}
	if err := d.roster.Grant(d.signer, keywire.Grant{Kind: keywire.GrantRevoke, Noise: key}); err != nil {
		if backup != "" {
			err = errors.Join(err, os.Rename(backup, d.appPath))
		}
		return "", err
	}
	changed = true
	if isApp {
		d.app = keywire.Key{}
		if err := d.endpoints.setApp(keywire.Key{}); err != nil {
			return "", err
		}
	}
	delete(d.seenKeys, key)
	if backup != "" {
		if err := os.Remove(backup); err != nil {
			return "", err
		}
	}
	return key.String(), nil
}

// revokePlugin removes the currently recorded devices admitted by id. It uses
// the same roster revocation as an individual removal, including live peers.
func (d *devices) revokePlugin(id string) (int, error) {
	if id == "" || len(id) > 64 {
		return 0, errors.New("invalid admission plugin id")
	}
	for _, c := range id {
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' {
			return 0, errors.New("invalid admission plugin id")
		}
	}
	count := 0
	for _, dev := range d.list() {
		if dev.AdmissionPlugin != id {
			continue
		}
		if _, err := d.revoke(dev.Key); err != nil {
			if errors.Is(err, errDeviceNotFound) {
				continue
			}
			return count, fmt.Errorf("revoked %d devices: %w", count, err)
		}
		count++
	}
	return count, nil
}
