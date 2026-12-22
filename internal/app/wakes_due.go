package app

import (
	"time"

	"github.com/Bowl42/vandra/internal/apppb"
)

const (
	// wakeSoon is how far ahead a wakeup counts as about to fire.
	wakeSoon = 2 * time.Minute
	// wakeLate is how long past its minute one of a cron expression may
	// yet fire: Claude Code puts some off, by half an hour at most.
	wakeLate = 30 * time.Minute
)

// wakesSoon says whether a wakeup of p's is about to fire, as is taken to
// be where that cannot be told. since is when the session last ran: what
// was due before then has fired.
func wakesSoon(p Process, since, now time.Time) bool {
	if len(p.Wakeups) == 0 {
		return true
	}
	for _, w := range p.Wakeups {
		if due := time.UnixMilli(w.GetDueMs()); due.After(now) {
			if !due.After(now.Add(wakeSoon)) {
				return true
			}
			continue
		}
		// Those not listed are due after those that are, if all say when.
		if p.MoreWakeups > 0 || scheduleSoon(w.GetSchedule(), since, now) {
			return true
		}
	}
	return false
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
