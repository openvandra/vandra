package agentprocess

import (
	"golang.org/x/sys/windows"
	"testing"
)

func assertGone(t *testing.T, pid int) {
	t.Helper()
	p, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	if err == windows.ERROR_INVALID_PARAMETER {
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = windows.CloseHandle(p) }()
	status, err := windows.WaitForSingleObject(p, 5000)
	if err != nil || status != windows.WAIT_OBJECT_0 {
		t.Fatalf("child %d survived tree termination: %d, %v", pid, status, err)
	}
}
