//go:build !cgo

package agentprocess

import "github.com/ebitengine/purego"

// The fixed RUSAGE_INFO_V0 layout from sys/resource.h.
type rusageInfoV0 struct {
	_        [16]byte // UUID
	_        [7]uint64
	physical uint64
	_        [2]uint64 // Start and exit times
}

var procPIDRusage func(pid, flavor int32, usage *rusageInfoV0) int32

func init() {
	if sym, err := purego.Dlsym(purego.RTLD_DEFAULT, "proc_pid_rusage"); err == nil {
		purego.RegisterFunc(&procPIDRusage, sym)
	}
}

func footprint(pid int) (uint64, bool) {
	var usage rusageInfoV0
	if procPIDRusage == nil || procPIDRusage(int32(pid), 0, &usage) != 0 {
		return 0, false
	}
	return usage.physical, true
}
