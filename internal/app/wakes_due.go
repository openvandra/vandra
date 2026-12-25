package app

import (
	"slices"
	"time"

	"github.com/openvandra/vandra/internal/apppb"
)

const (
	// wakeSoon is how far ahead a wakeup counts as about to fire.
	wakeSoon = 2 * time.Minute
	// wakeLate is how long past its minute one of a cron expression may
	// yet fire: Claude Code puts some off, by half an hour at most.
	wakeLate = 30 * time.Minute
	// wakeUnlisted is how long after a session last ran one it scheduled
	// and that was not listed since may be about to fire: ScheduleWakeup
	// sets one an hour ahead at most. One further ahead is not told of, and
	// would else hold its process for good.
	wakeUnlisted = 70 * time.Minute
)

// lastRun is when a session last ran: from when its latest turn started
// until it ended.
type lastRun struct{ from, until time.Time }

func lastRunOf(s *apppb.Session, latest *apppb.Turn) lastRun {
	from := s.GetActiveMs()
	return lastRun{time.UnixMilli(from), time.UnixMilli(max(from, latest.GetEndedMs()))}
}

// wakesSoon says whether a wakeup of p's is about to fire, as is taken to
// be where that cannot be told. What was due before its session last ran
// has fired.
func wakesSoon(p Process, ran lastRun, now time.Time) bool {
	if p.WakeupsStale {
		if now.Before(ran.until.Add(wakeUnlisted)) {
			return true
		}
		// That such a list has nothing due soon proves nothing; what it has
		// due soon may yet fire, and one that repeats fires again after what
		// was listed.
		return slices.ContainsFunc(p.Wakeups, func(w *apppb.ScheduledWakeup) bool {
			soon := func(due time.Time) bool { return due.After(now) && !due.After(now.Add(wakeSoon)) }
			c, ok := parseCron(w.GetSchedule())
			return soon(time.UnixMilli(w.GetDueMs())) || ok && soon(c.next(now))
		})
	}
	if len(p.Wakeups) == 0 {
		return true
	}
	var last time.Time
	for _, w := range p.Wakeups {
		due := time.UnixMilli(w.GetDueMs())
		if due.After(last) {
			last = due
		}
		if due.After(now) {
			if !due.After(now.Add(wakeSoon)) {
				return true
			}
			continue
		}
		if !missed(w, now) && scheduleSoon(w.GetSchedule(), ran.from, now) {
			return true
		}
	}
	// Those not listed are due after those that are, if all say when.
	return p.MoreWakeups > 0 && !last.After(now.Add(wakeSoon))
}

// missed says whether w was due at a time so long past, and at no other,
// that it does not fire any more.
func missed(w *apppb.ScheduledWakeup, now time.Time) bool {
	_, repeats := parseCron(w.GetSchedule())
	return !repeats && w.GetKind() != apppb.WakeupKind_WAKEUP_KIND_RECURRING &&
		w.GetDueMs() > 0 && now.Sub(time.UnixMilli(w.GetDueMs())) > wakeLate
}

// scheduleSoon says whether the cron expression schedule is about to fire,
// or was due after since and may yet, as it is taken to where it cannot be
// read.
func scheduleSoon(schedule string, since, now time.Time) bool {
	c, ok := parseCron(schedule)
	if !ok {
		return true
	}
	from := now.Add(-wakeLate)
	if since.After(from) {
		from = since
	}
	next := c.next(from)
	return !next.IsZero() && !next.After(now.Add(wakeSoon))
}

// dueMs is when w is due after now, in Unix milliseconds, 0 if not known.
func dueMs(w *apppb.ScheduledWakeup, now time.Time) int64 {
	if w.GetDueMs() > now.UnixMilli() {
		return w.GetDueMs()
	}
	if c, ok := parseCron(w.GetSchedule()); ok {
		if next := c.next(now); !next.IsZero() {
			return next.UnixMilli()
		}
	}
	return 0
}
