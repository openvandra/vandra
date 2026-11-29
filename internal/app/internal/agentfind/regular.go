package agentfind

import (
	"errors"
	"os"
)

// errNotRegular is a file that is not a regular one: a FIFO or device,
// which opening or reading could wait on forever.
var errNotRegular = errors.New("not a regular file")

// openRegular opens path for reading only if it is a regular file. It
// opens without waiting, so a FIFO put there meanwhile is refused rather
// than waited on.
func openRegular(path string) (*os.File, os.FileInfo, error) {
	if info, err := os.Stat(path); err != nil {
		return nil, nil, err
	} else if !info.Mode().IsRegular() {
		return nil, nil, errNotRegular
	}
	f, err := os.OpenFile(path, os.O_RDONLY|openNonblock, 0)
	if err != nil {
		return nil, nil, err
	}
	info, err := f.Stat()
	if err == nil && !info.Mode().IsRegular() {
		err = errNotRegular
	}
	if err != nil {
		_ = f.Close()
		return nil, nil, err
	}
	return f, info, nil
}
