package claude

import (
	"golang.org/x/sys/windows"
)

func (h *harness) gone(pid int) {
	h.t.Helper()
	p, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	if err == windows.ERROR_INVALID_PARAMETER {
		return
	}
	if err != nil {
		h.t.Fatal(err)
	}
	defer func() { _ = windows.CloseHandle(p) }()
	status, err := windows.WaitForSingleObject(p, 5000)
	if err != nil || status != windows.WAIT_OBJECT_0 {
		h.t.Fatalf("child %d still running: %d, %v", pid, status, err)
	}
}
