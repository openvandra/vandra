package claude

import (
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	ntdll            = windows.NewLazySystemDLL("ntdll.dll")
	ntSuspendProcess = ntdll.NewProc("NtSuspendProcess")
	ntResumeProcess  = ntdll.NewProc("NtResumeProcess")
)

func parentOf(t *testing.T, pid int) int {
	t.Helper()
	all, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = windows.CloseHandle(all) }()
	entry := windows.ProcessEntry32{Size: uint32(unsafe.Sizeof(windows.ProcessEntry32{}))}
	for err = windows.Process32First(all, &entry); err == nil; err = windows.Process32Next(all, &entry) {
		if int(entry.ProcessID) == pid {
			return int(entry.ParentProcessID)
		}
	}
	t.Fatalf("process %d is not listed: %v", pid, err)
	return 0
}

// freeze stops process pid where it is, and thaw has it go on.
func freeze(t *testing.T, pid int) { suspend(t, pid, ntSuspendProcess) }
func thaw(t *testing.T, pid int)   { suspend(t, pid, ntResumeProcess) }

func suspend(t *testing.T, pid int, call *windows.LazyProc) {
	t.Helper()
	p, err := windows.OpenProcess(windows.PROCESS_SUSPEND_RESUME, false, uint32(pid))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = windows.CloseHandle(p) }()
	if status, _, _ := call.Call(uintptr(p)); status != 0 {
		t.Fatalf("%s: %#x", call.Name, status)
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
