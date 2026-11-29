package browser

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

// pipes says the system passes a child a pipe.
const pipes = true

// attachPipe gives cmd the DevTools pipe: a child takes no descriptors by
// number here, so the handles it inherits are named on its command line.
// child closes the ends cmd took, once started; own closes those kept here.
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
	child, own = closers{callsR, repliesW}, closers{callsW, repliesR}
	in, out := windows.Handle(callsR.Fd()), windows.Handle(repliesW.Fd())
	for _, h := range []windows.Handle{in, out} {
		if err := windows.SetHandleInformation(h, windows.HANDLE_FLAG_INHERIT, windows.HANDLE_FLAG_INHERIT); err != nil {
			_ = child.Close()
			_ = own.Close()
			return nil, nil, nil, nil, err
		}
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.AdditionalInheritedHandles = append(cmd.SysProcAttr.AdditionalInheritedHandles, syscall.Handle(in), syscall.Handle(out))
	cmd.Args = append(cmd.Args, fmt.Sprintf("--remote-debugging-io-pipes=%d,%d", in, out))
	return repliesR, callsW, child, own, nil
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
