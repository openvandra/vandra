package app

import (
	"cmp"
	"runtime"
)

// These ceilings also apply to explicit operator overrides.
const (
	hardActive   = 256
	hardChildren = 2048
)

// Most turns wait on remote services. Budget four per CPU and half a GiB
// per local agent process. Listed children also include idle sessions.
func (limits SessionLimits) capacity(cpus int, memory uint64) SessionLimits {
	active := uint64(min(max(cpus, 1), hardActive/4)) * 4
	if memory > 0 {
		active = min(active, max(1, memory/(512<<20)))
	}
	return SessionLimits{
		MaxActive:   min(hardActive, cmp.Or(limits.MaxActive, uint(active))),
		MaxChildren: min(hardChildren, cmp.Or(limits.MaxChildren, 8*uint(active))),
	}
}

func (a *App) capacity() SessionLimits {
	return a.SessionLimits.capacity(runtime.GOMAXPROCS(0), a.slots.memory)
}
