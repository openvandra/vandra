package app

import (
	"strconv"
	"strings"
	"time"
)

// cron is a cron expression of five fields, in the machine's time, each
// the set of what it matches.
type cron struct {
	minutes, hours, days, months, weekdays uint64
	// either says a day matches by its date or its weekday, both being
	// given, rather than by both.
	either bool
}

// cronYears is how far ahead a cron expression is looked for: one of
// February 29th may be eight years off.
const cronYears = 8

func parseCron(expression string) (c cron, ok bool) {
	fields := strings.Fields(expression)
	if len(fields) != 5 {
		return c, false
	}
	for i, f := range []struct {
		set       *uint64
		low, high int
	}{{&c.minutes, 0, 59}, {&c.hours, 0, 23}, {&c.days, 1, 31}, {&c.months, 1, 12}, {&c.weekdays, 0, 7}} {
		if *f.set, ok = cronField(fields[i], f.low, f.high); !ok {
			return c, false
		}
	}
	if c.weekdays&(1<<7) != 0 {
		c.weekdays |= 1
	}
	c.either = fields[2] != "*" && fields[4] != "*"
	return c, true
}

// day says whether c matches some time of t's day.
func (c cron) day(t time.Time) bool {
	day, weekday := c.days&(1<<t.Day()) != 0, c.weekdays&(1<<int(t.Weekday())) != 0
	return c.months&(1<<int(t.Month())) != 0 && (day && weekday || c.either && (day || weekday))
}

// next is the first time after after that c matches, zero if none is near.
func (c cron) next(after time.Time) time.Time {
	after = after.Local()
	year, month, date := after.Date()
	for d := range cronYears * 366 {
		day := time.Date(year, month, date+d, 0, 0, 0, 0, time.Local)
		if !c.day(day) {
			continue
		}
		y, m, dd := day.Date()
		for h := range 24 {
			if c.hours&(1<<h) == 0 {
				continue
			}
			for minute := range 60 {
				if c.minutes&(1<<minute) == 0 {
					continue
				}
				if at := time.Date(y, m, dd, h, minute, 0, 0, time.Local); at.After(after) {
					return at
				}
			}
		}
	}
	return time.Time{}
}

// cronField is the set of what f, a field of a cron expression, matches
// between low and high.
func cronField(f string, low, high int) (set uint64, ok bool) {
	for part := range strings.SplitSeq(f, ",") {
		span, by, stepped := strings.Cut(part, "/")
		step := 1
		if stepped {
			n, err := strconv.Atoi(by)
			if err != nil || n < 1 {
				return 0, false
			}
			step = min(n, high+1)
		}
		from, to := low, high
		if span != "*" {
			first, last, ranged := strings.Cut(span, "-")
			var err error
			if from, err = strconv.Atoi(first); err != nil {
				return 0, false
			}
			switch {
			case ranged:
				if to, err = strconv.Atoi(last); err != nil {
					return 0, false
				}
			case !stepped:
				to = from
			}
		}
		if from < low || to > high || from > to {
			return 0, false
		}
		for n := from; n <= to; n += step {
			set |= 1 << n
		}
	}
	return set, true
}
