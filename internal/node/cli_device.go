package node

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	keywire "github.com/openvandra/keywire/go"
)

// cliDevice is the device the person at the Node's machine calls the API
// as, through the control socket: whoever may use the socket holds the
// Node's files, so is its owner. It is a member of the Network paired for
// good, listed with the other devices under the machine's name; revoked
// there, the next call pairs a new key.
type cliDevice struct {
	devs *devices
	path string
	name string
	mu   sync.Mutex
}

func newCLIDevice(dir string, devs *devices) *cliDevice {
	return &cliDevice{devs: devs, path: filepath.Join(dir, "cli-device.json")}
}

// key is the device's key, a member of the Network now.
func (c *cliDevice) key() (keywire.Key, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.name == "" {
		c.name = cliDeviceName(machineName())
	}
	for range 2 {
		kp, err := loadAppKey(c.path)
		if err != nil {
			return keywire.Key{}, err
		}
		changed, err := c.devs.grantMember(kp.Public, c.name, osMeta(nodeOS()))
		if changed {
			c.devs.changed()
		}
		if !c.devs.roster.Revoked(kp.Public) {
			if err != nil {
				return keywire.Key{}, err
			}
			if role, _, ok := c.devs.roster.Admit(kp.Public); ok && role == keywire.RoleMember {
				return kp.Public, nil
			}
			break
		}
		// Revoked: a new key stands for the machine from now on.
		if err := os.Remove(c.path); err != nil {
			return keywire.Key{}, err
		}
	}
	return keywire.Key{}, errors.New("node: the command line's device could not be paired")
}

func cliDeviceName(machine string) string {
	const suffix = " (command line)"
	machine = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.In(r, unicode.Cc, unicode.Cf, unicode.Zl, unicode.Zp) {
			return -1
		}
		return r
	}, strings.ToValidUTF8(machine, "")))
	for len(machine) > 64-len(suffix) {
		_, size := utf8.DecodeLastRuneInString(machine)
		machine = machine[:len(machine)-size]
	}
	machine = strings.TrimSpace(machine)
	if name := machine + suffix; machine != "" && keywire.ValidName(name) {
		return name
	}
	return "Command line"
}
