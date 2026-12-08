package agentprocess

import (
	"fmt"
	"os/exec"
	"sync"
	"syscall"
	"unsafe"

	"github.com/Bowl42/vandra/internal/app/internal/hidden"
	"golang.org/x/sys/windows"
)

// StartTied is Start: the job's processes end when its handle closes, as
// it does when this process dies.
func StartTied(cmd *exec.Cmd) (*Tree, error) { return Start(cmd) }

// Tree owns a job whose handle is never inherited by its processes.
type Tree struct {
	job  windows.Handle
	once sync.Once
}

func Start(cmd *exec.Cmd) (*Tree, error) {
	// No agent code runs before assignment, so no descendant can escape.
	// Breakaway is not enabled on the job. See:
	// https://learn.microsoft.com/windows/win32/procthread/job-objects
	// A separate console group keeps the Node's Ctrl+C from reaching agents.
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_SUSPENDED | windows.CREATE_NEW_PROCESS_GROUP}
	// A holder has no console, so an agent it starts would get a visible one.
	hidden.Hide(cmd)
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	t, err := OwnSuspended(cmd.Process.Pid)
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}
	return t, err
}

// OwnSuspended assigns a newly suspended process to a kill-on-close job
// before resuming its initial thread.
func OwnSuspended(pid int) (*Tree, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return nil, err
	}
	t := &Tree{job: job}
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
		t.Kill()
		return nil, err
	}
	if err := t.assign(pid); err != nil {
		t.Kill()
		return nil, fmt.Errorf("assign process job: %w", err)
	}
	return t, nil
}

func (t *Tree) assign(pid int) error {
	p, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(pid))
	if err != nil {
		return err
	}
	defer func() { _ = windows.CloseHandle(p) }()
	if err := windows.AssignProcessToJobObject(t.job, p); err != nil {
		return err
	}
	// os/exec closes the initial thread handle. A suspended process has only
	// that thread; find it through Toolhelp, then resume it after assignment.
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPTHREAD, 0)
	if err != nil {
		return err
	}
	defer func() { _ = windows.CloseHandle(snapshot) }()
	entry := windows.ThreadEntry32{Size: uint32(unsafe.Sizeof(windows.ThreadEntry32{}))}
	for err = windows.Thread32First(snapshot, &entry); err == nil; err = windows.Thread32Next(snapshot, &entry) {
		if entry.OwnerProcessID != uint32(pid) {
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
	return fmt.Errorf("find suspended agent thread: %w", err)
}

// Console events require a shared console and CTRL_BREAK is SIGBREAK in
// Node.js. There is no reliable SIGTERM equivalent for a headless Node;
// terminate the job immediately, within the caller's existing grace period.
func (t *Tree) Terminate() { t.Kill() }

func (t *Tree) Kill() {
	t.once.Do(func() { _ = windows.CloseHandle(t.job) })
}

// KillAgent stops the agent a holder runs as pid, for when its holder does
// not; what it started goes with the holder's job.
func KillAgent(pid int) {
	p, err := windows.OpenProcess(windows.PROCESS_TERMINATE, false, uint32(pid))
	if err != nil {
		return
	}
	defer func() { _ = windows.CloseHandle(p) }()
	_ = windows.TerminateProcess(p, 1)
}
