package agentprocess

import (
	"testing"

	"golang.org/x/sys/windows"
)

var ntSuspendProcess = windows.NewLazySystemDLL("ntdll.dll").NewProc("NtSuspendProcess")

// freeze stops process pid where it is.
func freeze(t *testing.T, pid int) {
	t.Helper()
	p, err := windows.OpenProcess(windows.PROCESS_SUSPEND_RESUME, false, uint32(pid))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = windows.CloseHandle(p) }()
	if status, _, _ := ntSuspendProcess.Call(uintptr(p)); status != 0 {
		t.Fatalf("not suspended: %#x", status)
	}
}

// end ends process pid if it is there; what a holder runs ends with it.
func end(pid int) {
	p, err := windows.OpenProcess(windows.PROCESS_TERMINATE, false, uint32(pid))
	if err != nil {
		return
	}
	defer func() { _ = windows.CloseHandle(p) }()
	_ = windows.TerminateProcess(p, 1)
}
