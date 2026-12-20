//go:build !windows

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

func TestPrivateExitProcess(t *testing.T) {
	if os.Getenv("VANDRA_TEST_PROCESS_PRIVACY") != "1" {
		cmd := exec.Command(os.Args[0], "-test.run=^TestPrivateExitProcess$")
		cmd.Env = append(os.Environ(), "VANDRA_TEST_PROCESS_PRIVACY=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		return
	}
	unix.Umask(0)
	if err := privateProcess(true); err != nil {
		t.Fatal(err)
	}
	var limit unix.Rlimit
	if err := unix.Getrlimit(unix.RLIMIT_CORE, &limit); err != nil || limit.Cur != 0 || limit.Max != 0 {
		t.Fatalf("core limit %v: %v", limit, err)
	}
	path := filepath.Join(t.TempDir(), "output")
	if err := os.WriteFile(path, nil, 0666); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(path); err != nil || st.Mode().Perm() != 0600 {
		t.Fatalf("private output: %v %v", st, err)
	}
}
