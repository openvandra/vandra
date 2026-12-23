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

// queueRoom bounds one session's queue, steering included. Its entries
// sit on disk, but every update of the session reads and rewrites its
// index and the steering it carries, so the bound keeps that a small
// part of the host's memory. Past it a message is refused: it is the one
// ceiling a queue keeps, against filling the Node.
type queueRoom struct {
	entries int
	bytes   int64
}

const (
	minQueueBytes = 256 << 10
	// hardQueueBytes holds whatever the host: an index that size is
	// rewritten with each message.
	hardQueueBytes = 16 << 20
	// queueEntryBytes is what each entry is counted as, for how many there
	// may be.
	queueEntryBytes = 4 << 10
)

// queueRoomFor gives a session a thousandth of the host's memory.
func queueRoomFor(memory uint64) queueRoom {
	b := int64(minQueueBytes)
	if memory > 0 {
		b = int64(min(hardQueueBytes, max(minQueueBytes, memory/1024)))
	}
	return queueRoom{entries: int(b / queueEntryBytes), bytes: b}
}

func (a *App) queueRoom() queueRoom {
	if a.queueLimit.entries > 0 {
		return a.queueLimit
	}
	return queueRoomFor(a.slots.memory)
}

const (
	// A watch waits its turn to run with the others (watchChecks,
	// watchWaits); what it costs is its row, read with each scan of them.
	minWatches  = 64
	hardWatches = 1024
)

// watchRoom is how many watches the Node keeps: sixteen per CPU.
func (a *App) watchRoom() int {
	if a.watchLimit > 0 {
		return a.watchLimit
	}
	return min(hardWatches, max(minWatches, 16*runtime.GOMAXPROCS(0)))
}
