package agentprocess

import (
	"context"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var getProcessMemoryInfo = windows.NewLazySystemDLL("kernel32.dll").NewProc("K32GetProcessMemoryInfo")

// processMemoryCounters is PROCESS_MEMORY_COUNTERS.
type processMemoryCounters struct {
	cb                         uint32
	pageFaultCount             uint32
	peakWorkingSetSize         uintptr
	workingSetSize             uintptr
	quotaPeakPagedPoolUsage    uintptr
	quotaPagedPoolUsage        uintptr
	quotaPeakNonPagedPoolUsage uintptr
	quotaNonPagedPoolUsage     uintptr
	pagefileUsage              uintptr
	peakPagefileUsage          uintptr
}

// checkEvery is how many processes go by between looks at whether
// measuring was given up.
const checkEvery = 256

// Measure sums the process tree of each of roots, as the system lists
// them now: the working set of each process, and when it started. It
// lists at most maxListed processes, and stops when ctx ends.
func Measure(ctx context.Context, roots []int) (map[int]Usage, error) {
	if len(roots) == 0 {
		return map[int]Usage{}, nil
	}
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, err
	}
	defer func() { _ = windows.CloseHandle(snapshot) }()
	var procs []listed
	entry := windows.ProcessEntry32{Size: uint32(unsafe.Sizeof(windows.ProcessEntry32{}))}
	for err = windows.Process32First(snapshot, &entry); err == nil && len(procs) < maxListed; err = windows.Process32Next(snapshot, &entry) {
		if len(procs)%checkEvery == 0 && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		procs = append(procs, listed{pid: int(entry.ProcessID), parent: int(entry.ParentProcessID)})
	}
	// Only those in the roots' trees by their parents are asked about; a
	// parent's id that another process took over is told apart by when
	// each started, as trees sums them.
	for n, i := range descendants(procs, roots) {
		if n%checkEvery == 0 && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		procs[i].rss, procs[i].started = query(procs[i].pid)
	}
	return trees(procs, roots), nil
}

// query is the working set of process pid and when it started; zero where
// it cannot be asked.
func query(pid int) (uint64, time.Time) {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return 0, time.Time{}
	}
	defer func() { _ = windows.CloseHandle(h) }()
	var created, exited, kernel, user windows.Filetime
	var started time.Time
	if windows.GetProcessTimes(h, &created, &exited, &kernel, &user) == nil {
		started = time.Unix(0, created.Nanoseconds())
	}
	c := processMemoryCounters{cb: uint32(unsafe.Sizeof(processMemoryCounters{}))}
	if r, _, _ := getProcessMemoryInfo.Call(uintptr(h), uintptr(unsafe.Pointer(&c)), uintptr(c.cb)); r == 0 {
		return 0, started
	}
	return uint64(c.workingSetSize), started
}
