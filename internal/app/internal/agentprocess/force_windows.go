package agentprocess

import (
	"context"
	"errors"
	"fmt"
	"net"
	"unsafe"

	"golang.org/x/sys/windows"
)

// getPeerPid is SIO_AF_UNIX_GETPEERPID.
const getPeerPid = 0x58000100

// stillActive is the exit code of a process that has not ended.
const stillActive = 259

// startOf is when process pid started, and whether it has ended.
func startOf(pid int) (started uint64, ended bool, err error) {
	p, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		if errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
			err = errGone
		}
		return 0, false, err
	}
	defer func() { _ = windows.CloseHandle(p) }()
	return startOfHandle(p)
}

func startOfHandle(p windows.Handle) (started uint64, ended bool, err error) {
	var created, exited, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(p, &created, &exited, &kernel, &user); err != nil {
		return 0, false, err
	}
	// Its exit code is there before what it had open is closed, the socket
	// it served among that; it is signaled only after.
	event, err := windows.WaitForSingleObject(p, 0)
	if err != nil {
		return 0, false, err
	}
	return uint64(created.Nanoseconds()), event == windows.WAIT_OBJECT_0, nil
}

// kill ends i. What it started is in its holder's job, and ends with that.
func (i identity) kill(bool) error {
	if err := i.confirm(); err != nil {
		return err
	}
	p, err := windows.OpenProcess(windows.PROCESS_TERMINATE|windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE, false, uint32(i.pid))
	if err != nil {
		return fmt.Errorf("hold: process %d was not ended: %w", i.pid, err)
	}
	defer func() { _ = windows.CloseHandle(p) }()
	// The handle holds on to one process, whatever becomes of its id.
	switch started, ended, err := startOfHandle(p); {
	case err != nil:
		return err
	case started != i.started:
		return fmt.Errorf("hold: process %d was not ended: it cannot be told to be the same one", i.pid)
	case ended:
		return nil
	}
	if err := windows.TerminateProcess(p, 1); err != nil {
		// One already ending cannot be ended again.
		var code uint32
		if windows.GetExitCodeProcess(p, &code) == nil && code != stillActive {
			return nil
		}
		return err
	}
	return nil
}

// holderTakesAgent says whether the agent ends with its holder, as here it
// does with the holder's job.
const holderTakesAgent = true

// agentsOf is what holder runs. That ends with the holder's job, but only
// some time after the holder: it is given to be waited for.
func agentsOf(ctx context.Context, holder identity) ([]identity, error) {
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, err
	}
	defer func() { _ = windows.CloseHandle(snapshot) }()
	var agents []identity
	entry := windows.ProcessEntry32{Size: uint32(unsafe.Sizeof(windows.ProcessEntry32{}))}
	for err = windows.Process32First(snapshot, &entry); err == nil; err = windows.Process32Next(snapshot, &entry) {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if int(entry.ParentProcessID) != holder.pid {
			continue
		}
		// A child outlives its parent, whose id may since be the holder's.
		if i := identify(int(entry.ProcessID)); i.started >= holder.started && i.started != 0 && holder.started != 0 {
			agents = append(agents, i)
		}
	}
	if !errors.Is(err, windows.ERROR_NO_MORE_FILES) {
		return nil, err
	}
	// Were its id another's by now, these would be that one's.
	if err := holder.confirm(); err != nil {
		return nil, err
	}
	return agents, nil
}

// peerPid is the process serving c, zero where the system does not say.
func peerPid(c net.Conn) int {
	u, ok := c.(*net.UnixConn)
	if !ok {
		return 0
	}
	raw, err := u.SyscallConn()
	if err != nil {
		return 0
	}
	var pid, n uint32
	_ = raw.Control(func(fd uintptr) {
		err = windows.WSAIoctl(windows.Handle(fd), getPeerPid, nil, 0, (*byte)(unsafe.Pointer(&pid)), uint32(unsafe.Sizeof(pid)), &n, nil, 0)
	})
	if err != nil {
		return 0
	}
	return int(pid)
}
