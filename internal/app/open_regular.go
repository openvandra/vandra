package app

import (
	"errors"
	"os"
)

var errNotFile = errors.New("not a file")

// openRegular opens the regular file at path to read, refusing anything
// else, without waiting on a special file (a pipe with no writer would
// hold the open forever) and checking the file opened, not the path.
func openRegular(path string) (*os.File, os.FileInfo, error) {
	f, err := openNoWait(path)
	if err != nil {
		return nil, nil, err
	}
	info, err := f.Stat()
	if err == nil && !info.Mode().IsRegular() {
		err = errNotFile
	}
	if err != nil {
		_ = f.Close()
		return nil, nil, err
	}
	return f, info, nil
}
