//go:build !windows

package browser

import (
	"errors"
	"io"
	"os"
	"os/exec"
)

// pipes says the system passes a child a pipe by number.
const pipes = true

// attachPipe gives cmd the DevTools pipe: it reads calls on fd 3 and
// writes replies on fd 4. child closes the ends cmd took, once started;
// own closes those kept here.
func attachPipe(cmd *exec.Cmd) (r io.Reader, w io.Writer, child, own io.Closer, err error) {
	callsR, callsW, err := os.Pipe()
	if err != nil {
		return nil, nil, nil, nil, err
	}
	repliesR, repliesW, err := os.Pipe()
	if err != nil {
		_ = callsR.Close()
		_ = callsW.Close()
		return nil, nil, nil, nil, err
	}
	cmd.ExtraFiles = []*os.File{callsR, repliesW}
	return repliesR, callsW, closers{callsR, repliesW}, closers{callsW, repliesR}, nil
}

type closers []*os.File

func (c closers) Close() error {
	var errs []error
	for _, f := range c {
		if err := f.Close(); err != nil && !errors.Is(err, os.ErrClosed) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}
