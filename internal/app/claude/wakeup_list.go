package claude

import (
	"cmp"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/openvandra/vandra/internal/apppb"
)

const (
	// maxSchedule bounds the schedule kept of a wakeup, maxWakeupID its id,
	// and maxWakeups how many are kept.
	maxSchedule = 40
	maxWakeupID = 64
	maxWakeups  = 32
)

// wakeups is what is known of those a process has scheduled.
type wakeups struct {
	// known says the list is as Claude Code last gave it, and nothing was
	// scheduled since, or that there was never a turn to schedule any.
	known bool
	// called says a tool that schedules was called since, which the
	// transcript may not tell of yet.
	called bool
	// durable says one was saved in the project, which no list has: only
	// the end of the process clears it.
	durable bool
	// fresh says the process began its conversation, so that all it
	// scheduled was seen; of any other the transcript tells.
	fresh bool
	// count is how many there are, and list the first due of them.
	count int
	list  []scheduled
	// since are the tools that schedule called since the last list.
	since schedulers
	// seen moves on with all that is learnt of them.
	seen int
}

// scheduled is one wakeup. Next is when it is due, in Unix milliseconds,
// zero where Claude Code does not say.
type scheduled struct {
	ID       string           `json:"id,omitempty"`
	Kind     apppb.WakeupKind `json:"kind,omitempty"`
	Schedule string           `json:"schedule,omitempty"`
	Next     int64            `json:"next,omitempty"`
}

// schedulers are the tools of Claude Code's that schedule a wakeup, as
// called. Durable is CronCreate saving it in the project.
type schedulers struct {
	Cron    bool `json:"cron,omitempty"`
	Self    bool `json:"self,omitempty"`
	Durable bool `json:"durable,omitempty"`
}

func (s schedulers) any() bool { return s.Cron || s.Self }

// once is how one due once was scheduled, if new since the last list: the
// list has both tools' alike.
func (s schedulers) once() apppb.WakeupKind {
	switch {
	case s.Cron && !s.Self:
		return apppb.WakeupKind_WAKEUP_KIND_ONCE
	case s.Self && !s.Cron:
		return apppb.WakeupKind_WAKEUP_KIND_SELF
	}
	return apppb.WakeupKind_WAKEUP_KIND_UNSPECIFIED
}

// keptWakeups is wakeups as the holder keeps it for the next Node.
type keptWakeups struct {
	Known   bool        `json:"known,omitempty"`
	Called  bool        `json:"called,omitempty"`
	Durable bool        `json:"durable,omitempty"`
	Fresh   bool        `json:"fresh,omitempty"`
	Count   int         `json:"count,omitempty"`
	List    []scheduled `json:"list,omitempty"`
	Since   schedulers  `json:"since,omitzero"`
}

func (w wakeups) keep() *keptWakeups {
	return &keptWakeups{w.known, w.called, w.durable, w.fresh, w.count, w.list, w.since}
}

// wakeups gives back what was kept; of nothing kept, as by an earlier
// version, nothing is known.
func (k *keptWakeups) wakeups() wakeups {
	if k == nil {
		return wakeups{}
	}
	return wakeups{known: k.Known, called: k.Called, durable: k.Durable, fresh: k.Fresh, count: k.Count, list: k.List, since: k.Since}
}

// text says when the session is to wake, empty with nothing scheduled as
// far as known.
func (w wakeups) text(now time.Time) string {
	if w.count == 0 {
		return ""
	}
	var next int64
	var schedule string
	for _, s := range w.list {
		if s.Next > 0 && (next == 0 || s.Next < next) {
			next = s.Next
		}
		schedule = cmp.Or(schedule, s.Schedule)
	}
	switch at := time.UnixMilli(next); {
	case at.After(now):
		return "next at " + at.Format("2006-01-02 15:04 -07:00")
	case schedule != "":
		return "cron " + schedule
	}
	return "time unknown"
}

// scheduled are those listed, and how many others there are.
func (w wakeups) scheduled() (list []*apppb.ScheduledWakeup, more int) {
	for _, s := range w.list {
		list = append(list, &apppb.ScheduledWakeup{Kind: s.Kind, Schedule: s.Schedule, DueMs: s.Next})
	}
	return list, w.count - len(list)
}

// wakeup is one of those Claude Code lists. 2.1.355 gives the time of
// what CronCreate repeats with a fraction.
type wakeup struct {
	ID        string  `json:"id"`
	Schedule  string  `json:"schedule"`
	Recurring bool    `json:"recurring"`
	Next      float64 `json:"next_fire_at"`
}

// UnmarshalJSON leaves out a field in another shape, as its time: the list
// tells what is scheduled all the same.
func (c *wakeup) UnmarshalJSON(b []byte) error {
	if b[0] != '{' {
		return errors.New("not a wakeup")
	}
	type plain wakeup
	_ = json.Unmarshal(b, (*plain)(c))
	return nil
}

// due is when c is, in Unix milliseconds, zero where it does not say or
// says what is no time, as past the year 9999.
func (c wakeup) due() int64 {
	if c.Next < 1 || c.Next >= 253402300800000 {
		return 0
	}
	return int64(c.Next)
}

// take takes the list Claude Code gave. None, or one in another shape, as
// from an older release, leaves what is scheduled unknown, and what was
// called since as it was: the transcript has none of a subagent's calls.
func (w *wakeups) take(crons *[]wakeup) {
	w.seen++
	w.known = crons != nil
	if !w.known {
		return
	}
	w.called = false
	before := map[string]apppb.WakeupKind{}
	for _, s := range w.list {
		if s.ID != "" {
			before[s.ID] = s.Kind
		}
	}
	var list []scheduled
	for _, c := range *crons {
		s := scheduled{Next: c.due()}
		if len(c.ID) <= maxWakeupID {
			s.ID = c.ID
		}
		if len(c.Schedule) <= maxSchedule {
			s.Schedule = c.Schedule
		}
		kind, listed := before[s.ID]
		switch {
		case c.Recurring:
			s.Kind = apppb.WakeupKind_WAKEUP_KIND_RECURRING
		case listed:
			s.Kind = kind
		default:
			s.Kind = w.since.once()
		}
		list = append(list, s)
	}
	slices.SortStableFunc(list, func(x, y scheduled) int { return cmp.Compare(x.Next, y.Next) })
	w.count, w.list, w.since = len(list), list[:min(len(list), maxWakeups)], schedulers{}
}
