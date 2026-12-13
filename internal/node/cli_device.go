package node

import (
	"errors"
	"os"
	"path/filepath"
	"sync"

	keywire "github.com/Bowl42/keywire/go"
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

// maxCLIMachineName keeps the device's name within what the roster takes.
const maxCLIMachineName = 40

// cliDeviceName is what the device is listed as: its machine's name.
func cliDeviceName(machine string) string {
	if machine == "" {
		return "Command line"
	}
	if r := []rune(machine); len(r) > maxCLIMachineName {
		machine = string(r[:maxCLIMachineName])
	}
	return machine + " (command line)"
}
