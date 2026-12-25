package app

import (
	"cmp"
	"time"

	"github.com/openvandra/vandra/internal/apppb"
)

func (w *sessionWatch) setSchedule(timer *apppb.WatchTimer, limit uint32) error {
	w.TimerAt = w.Next
	w.MaxFires = int(cmp.Or(limit, 20))
	zone := timer.GetDailyZone()
	if zone == "" {
		if timer.GetEveryS() < 15 || timer.GetEveryS() > 86400 {
			return invalid("a repeating timer needs every_s from 15 to 86400 or daily_zone")
		}
		w.Every = time.Duration(timer.GetEveryS()) * time.Second
		w.MaxFires = min(w.MaxFires, 1+int(w.Expires.Sub(w.Next)/w.Every))
		return nil
	}
	if timer.GetEveryS() != 0 {
		return invalid("pass either every_s or daily_zone")
	}
	if len(zone) > 128 || zone == "Local" {
		return invalid("daily_zone must be an IANA time zone")
	}
	loc, err := time.LoadLocation(zone)
	if err != nil {
		return invalid("daily_zone must be an IANA time zone")
	}
	// Resolve the entire seven-day window once. A restart on a machine
	// with a different local zone cannot change an existing schedule.
	first := w.TimerAt.In(loc)
	w.Daily = []time.Time{first.UTC()}
	date := time.Date(first.Year(), first.Month(), first.Day(), 0, 0, 0, 0, time.UTC)
	for day := 1; day <= 8; day++ {
		at := first.AddDate(0, 0, day)
		if at.After(w.Expires) {
			break
		}
		// AddDate normalizes a missing hour or date into another one.
		// Skip that date. A repeated hour has only one entry.
		if at.Format(time.TimeOnly) != first.Format(time.TimeOnly) ||
			at.Format(time.DateOnly) != date.AddDate(0, 0, day).Format(time.DateOnly) {
			continue
		}
		w.Daily = append(w.Daily, at.UTC())
	}
	w.MaxFires = min(w.MaxFires, len(w.Daily))
	return nil
}

// Keep the original cadence through restarts and queue backpressure.
// Never replay missed intervals as a burst of turns.
func (w *sessionWatch) nextTimer(now time.Time) time.Time {
	if w.Every > 0 {
		return now.Add(w.Every - now.Sub(w.TimerAt)%w.Every)
	}
	for _, at := range w.Daily {
		if at.After(now) {
			return at
		}
	}
	return time.Time{}
}
