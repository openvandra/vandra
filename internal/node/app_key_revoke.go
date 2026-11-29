package node

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

// moveAppKey keeps revocation reversible until the roster grant succeeds.
// A stopped Node cannot reload the moved key after a successful revoke.
func (d *devices) moveAppKey() (string, error) {
	backup, err := os.CreateTemp(filepath.Dir(d.appPath), "app-device.revoked.*")
	if err != nil {
		return "", err
	}
	name := backup.Name()
	if err := backup.Close(); err != nil {
		_ = os.Remove(name)
		return "", err
	}
	if err := os.Rename(d.appPath, name); err != nil {
		_ = os.Remove(name)
		if errors.Is(err, fs.ErrNotExist) {
			return "", nil
		}
		return "", err
	}
	return name, nil
}
