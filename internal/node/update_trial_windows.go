package node

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"unsafe"

	"github.com/Bowl42/vandra/internal/apppb"
	"golang.org/x/sys/windows"
)

// errAppControl is ERROR_SYSTEM_INTEGRITY_POLICY_VIOLATION, Smart App
// Control's.
const errAppControl = windows.Errno(4551)

func (t *trials) recoverDirectories() {}

func (t *trials) record(string) error { return nil }

func errnoReason(e syscall.Errno) apppb.UpdateFailureReason {
	switch e {
	case windows.ERROR_DISK_FULL, windows.ERROR_HANDLE_DISK_FULL:
		return apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_NO_SPACE
	case windows.ERROR_NOT_ENOUGH_MEMORY, windows.ERROR_OUTOFMEMORY, windows.ERROR_COMMITMENT_LIMIT, windows.ERROR_NO_SYSTEM_RESOURCES:
		return apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_NO_MEMORY
	case windows.ERROR_SHARING_VIOLATION, windows.ERROR_LOCK_VIOLATION, windows.ERROR_VIRUS_INFECTED, windows.ERROR_VIRUS_DELETED,
		windows.ERROR_ACCESS_DISABLED_BY_POLICY, errAppControl, windows.WSAEADDRINUSE, windows.WSAEACCES:
		return apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_SYSTEM
	}
	return 0
}

func notLoadable(err error) bool {
	return errors.Is(err, windows.ERROR_BAD_EXE_FORMAT) || errors.Is(err, windows.ERROR_EXE_MACHINE_TYPE_MISMATCH)
}

// startTrial starts cmd in a job, which end ends with all that cmd started.
// It is assigned before cmd runs, so nothing escapes.
func startTrial(cmd *exec.Cmd) (end func(), err error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return nil, err
	}
	end = func() { _ = windows.CloseHandle(job) }
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
		end()
		return nil, err
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW | windows.CREATE_SUSPENDED}
	if err := cmd.Start(); err != nil {
		end()
		return nil, err
	}
	if err := resumeIn(job, uint32(cmd.Process.Pid)); err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		end()
		return nil, err
	}
	return end, nil
}

// resumeIn puts the suspended process pid in job and lets it run. It has
// one thread, whose handle os/exec closed.
func resumeIn(job windows.Handle, pid uint32) error {
	p, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, pid)
	if err != nil {
		return err
	}
	defer func() { _ = windows.CloseHandle(p) }()
	if err := windows.AssignProcessToJobObject(job, p); err != nil {
		return err
	}
	threads, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPTHREAD, 0)
	if err != nil {
		return err
	}
	defer func() { _ = windows.CloseHandle(threads) }()
	entry := windows.ThreadEntry32{Size: uint32(unsafe.Sizeof(windows.ThreadEntry32{}))}
	for err = windows.Thread32First(threads, &entry); err == nil; err = windows.Thread32Next(threads, &entry) {
		if entry.OwnerProcessID != pid {
			continue
		}
		thread, err := windows.OpenThread(windows.THREAD_SUSPEND_RESUME, false, entry.ThreadID)
		if err != nil {
			return err
		}
		defer func() { _ = windows.CloseHandle(thread) }()
		_, err = windows.ResumeThread(thread)
		return err
	}
	return err
}

func exitReason(s *os.ProcessState) apppb.UpdateFailureReason {
	switch code := windows.NTStatus(uint32(s.ExitCode())); code {
	case windows.STATUS_NO_MEMORY, windows.STATUS_COMMITMENT_LIMIT:
		return apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_NO_MEMORY
	case windows.STATUS_ACCESS_DENIED, windows.STATUS_CONTROL_C_EXIT:
		return apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_KILLED
	default:
		if code >= 0xC0000000 {
			return apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_CRASHED
		}
	}
	return 0
}

func systemEnv() []string {
	root := os.Getenv("SystemRoot")
	env := []string{"PATH=" + filepath.Join(root, "System32") + ";" + root}
	for _, name := range []string{"SystemRoot", "SystemDrive", "windir", "ComSpec", "PATHEXT"} {
		if v := os.Getenv(name); v != "" {
			env = append(env, name+"="+v)
		}
	}
	return env
}
