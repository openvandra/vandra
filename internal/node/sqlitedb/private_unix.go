//go:build !windows

package sqlitedb

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

// PrivateFile creates the database before SQLite can apply its own defaults.
// SQLite also uses the database mode when creating WAL files.
func PrivateFile(path string) error {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0600)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() {
		return errors.New("expected a regular database file")
	}
	return f.Chmod(0600)
}
