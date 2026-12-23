package agentprocess

import (
	"bytes"
	"errors"
	"net"
	"os"
	"strconv"

	"golang.org/x/sys/unix"
)

// statOf is what the system tells of process pid after its name: its state,
// its parent, its group and more.
func statOf(pid int) ([][]byte, error) {
	stat, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, unix.ESRCH) {
		return nil, errGone
	}
	if err != nil {
		return nil, err
	}
	// The name is in parentheses and may hold any byte.
	fields := bytes.Fields(stat[bytes.LastIndexByte(stat, ')')+1:])
	if len(fields) < 20 {
		return nil, errors.New("hold: unreadable process status")
	}
	return fields, nil
}

// startOf is when process pid started, and whether it has ended.
func startOf(pid int) (started uint64, ended bool, err error) {
	fields, err := statOf(pid)
	if err != nil {
		return 0, false, err
	}
	// How many threads it has is the 18th, the start in ticks since boot
	// the 20th.
	started, err = strconv.ParseUint(string(fields[19]), 10, 64)
	// The first thread may be done before the others, which hold on to the
	// process's files, its socket among them, until they are too.
	threads := string(fields[17])
	ended = (fields[0][0] == 'Z' || fields[0][0] == 'X') && (threads == "0" || threads == "1")
	return started, ended, err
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
	var peer *unix.Ucred
	_ = raw.Control(func(fd uintptr) {
		peer, err = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
	})
	if err != nil || peer == nil {
		return 0
	}
	return int(peer.Pid)
}
