package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/node"
)

// A trial asks no router, STUN server or neighbour anything: watched while
// it runs, it holds no UDP socket and no connection beyond the machine.
func TestTrialReachesForNothing(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "vt")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	cmd := exec.CommandContext(t.Context(), os.Args[0], node.TrialCommand, "--protocol", "1", "--dir", dir, "--", "--lan")
	cmd.Env = append(os.Environ(), "HOME="+filepath.Join(dir, "home"))
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = stdin.Close() }()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	ended := make(chan error, 1)
	go func() { ended <- cmd.Wait() }()
	listened := false
	for {
		select {
		case err := <-ended:
			if err != nil || !listened {
				t.Fatalf("trial: %v; seen listening: %v", err, listened)
			}
			return
		case <-time.After(2 * time.Millisecond):
		}
		own := socketsOf(cmd.Process.Pid)
		for _, table := range []string{"udp", "udp6", "tcp", "tcp6"} {
			for _, s := range socketTable(table) {
				if !own[s.inode] {
					continue
				}
				if strings.HasPrefix(table, "udp") || !s.local() {
					t.Fatalf("the trial holds a %s socket to %s", table, s.remote)
				}
				listened = true
			}
		}
	}
}

type procSocket struct{ remote, inode string }

// local says the socket is connected to nothing, or to this machine.
func (s procSocket) local() bool {
	addr, _, _ := strings.Cut(s.remote, ":")
	return strings.Trim(addr, "0") == "" || strings.HasSuffix(addr, "0100007F") || addr == strings.Repeat("0", 24)+"01000000"
}

func socketTable(name string) []procSocket {
	b, _ := os.ReadFile("/proc/net/" + name)
	var list []procSocket
	for _, line := range strings.Split(string(b), "\n") {
		if f := strings.Fields(line); len(f) > 9 && f[0] != "sl" {
			list = append(list, procSocket{remote: f[2], inode: f[9]})
		}
	}
	return list
}

func socketsOf(pid int) map[string]bool {
	fds, _ := filepath.Glob("/proc/" + strconv.Itoa(pid) + "/fd/*")
	own := map[string]bool{}
	for _, fd := range fds {
		link, _ := os.Readlink(fd)
		if inode, ok := strings.CutPrefix(link, "socket:["); ok {
			own[strings.TrimSuffix(inode, "]")] = true
		}
	}
	return own
}
