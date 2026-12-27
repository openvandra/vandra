//go:build !unix && !windows

package node

import (
	"errors"
	"os"
)

// openRegularUpload opens a regular file without following a final symlink.
func openRegularUpload(path string) (*os.File, os.FileInfo, error) {
	linfo, err := os.Lstat(path)
	if err != nil {
		return nil, nil, err
	}
	if linfo.Mode()&os.ModeSymlink != 0 {
		return nil, nil, errors.New("attachment must be a regular file (symlinks are not allowed)")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		_ = f.Close()
		if err != nil {
			return nil, nil, err
		}
		return nil, nil, errors.New("attachment must be a regular file")
	}
	return f, info, nil
}
