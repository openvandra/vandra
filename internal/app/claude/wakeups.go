package claude

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"time"

	"github.com/Bowl42/vandra/internal/app"
)

// The wakeups a session schedules, with ScheduleWakeup, CronCreate or
// /loop, live in its Claude Code and are lost with it. They are no
// background tasks and it does not list them as such: it gives the whole
// list to a Stop hook, as each of its turns completes. That list leaves
// out what CronCreate saved in the project, being durable.

// transcriptLimit bounds reading a transcript for what was scheduled.
const transcriptLimit = 5 * time.Second

// stopHook names the hook in what start registers.
const stopHook = "stop"

// hookTimeout is how many seconds Claude Code waits for the hook's
// answer, as while no Node is there to give one, before it goes on.
const hookTimeout = 5

// maxSchedule bounds the schedule shown of a wakeup.
const maxSchedule = 40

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
	count int
	// next is when the first is due, in Unix milliseconds, zero where
	// Claude Code does not say; schedule is one's cron expression.
	next     int64
	schedule string
	// seen moves on with all that is learnt of them.
	seen int
}

// text says when the session is to wake, empty with nothing scheduled as
// far as known.
func (w wakeups) text(now time.Time) string {
	switch at := time.UnixMilli(w.next); {
	case w.count == 0:
		return ""
	case at.After(now):
		return "next at " + at.Format("2006-01-02 15:04 -07:00")
	case w.schedule != "":
		return "cron " + w.schedule
	}
	return "time unknown"
}

// hookFrame consumes the hooks registered at start. Each is answered at
// once, as Claude Code holds its turn open for the answer.
func (p *process) hookFrame(f frame) bool {
	if f.Type != "control_request" {
		return false
	}
	var req struct {
		Subtype string          `json:"subtype"`
		Hook    string          `json:"callback_id"`
		Input   json.RawMessage `json:"input"`
	}
	if json.Unmarshal(f.Request, &req) != nil || req.Subtype != "hook_callback" {
		return false
	}
	if req.Hook == stopHook {
		p.setWakeups(req.Input)
	}
	p.queueMCPResponse(mcpResponse{requestID: f.RequestID, hook: true})
	return true
}

// setWakeups takes the list in input, a Stop hook's.
func (p *process) setWakeups(input json.RawMessage) {
	var in struct {
		Crons *[]wakeup `json:"session_crons"`
	}
	if json.Unmarshal(input, &in) != nil {
		in.Crons = nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.wakeups.take(in.Crons)
}

// initWakeups takes the list in p's answer to initialize, which tells what
// a resumed conversation took up again; older releases give none.
func (p *process) initWakeups() {
	var in struct {
		Work struct {
			Crons *[]wakeup `json:"session_cron_list"`
		} `json:"work_in_flight"`
	}
	if json.Unmarshal(p.init, &in) != nil {
		in.Work.Crons = nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	// What the process said since its answer is newer.
	if p.wakeups.seen == 0 {
		p.wakeups.take(in.Work.Crons)
	}
}

// wakeup is one of those Claude Code lists. 2.1.355 gives the time of
// what CronCreate repeats with a fraction.
type wakeup struct {
	Schedule string  `json:"schedule"`
	Next     float64 `json:"next_fire_at"`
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
	w.count, w.next, w.schedule = len(*crons), 0, ""
	for _, c := range *crons {
		if next := c.due(); next > 0 && (w.next == 0 || next < w.next) {
			w.next = next
		}
		if w.schedule == "" && len(c.Schedule) <= maxSchedule {
			w.schedule = c.Schedule
		}
	}
}

// scheduling notes that Claude Code scheduled something: until its next
// Stop hook, which an interrupted turn never gets to, what is not known.
func (p *process) scheduling(durable bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.wakeups.known, p.wakeups.called = false, true
	p.wakeups.durable = p.wakeups.durable || durable
	p.wakeups.seen++
}

// wakesNow says when p is to wake its session, empty if not known to.
func (p *process) wakesNow() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.wakeups.text(time.Now())
}

// schedules says whether message, an assistant's, calls a tool that
// schedules a wakeup, and whether to save it in the project. One that
// cannot be read and names the tool may schedule.
func schedules(message []byte) (called, durable bool) {
	if !namesSchedule(message) {
		return false, false
	}
	var m struct {
		Content []struct {
			Type  string          `json:"type"`
			Name  string          `json:"name"`
			Input json.RawMessage `json:"input"`
		} `json:"content"`
	}
	if json.Unmarshal(message, &m) != nil {
		return true, false
	}
	for _, c := range m.Content {
		if c.Type != "tool_use" || c.Name != "CronCreate" && c.Name != "ScheduleWakeup" {
			continue
		}
		called = true
		var in struct {
			Durable json.RawMessage `json:"durable"`
		}
		if c.Name == "CronCreate" && json.Unmarshal(c.Input, &in) == nil {
			// Claude Code takes the word for the value.
			durable = durable || string(in.Durable) == `true` || string(in.Durable) == `"true"`
		}
	}
	return called, durable
}

func namesSchedule(b []byte) bool {
	return bytes.Contains(b, []byte("CronCreate")) || bytes.Contains(b, []byte("ScheduleWakeup"))
}

// everScheduled says whether the transcript at path shows the session
// ever scheduling a wakeup, and one saved in the project.
func everScheduled(ctx context.Context, path string) (ever, durable bool, err error) {
	deadline := time.Now().Add(transcriptLimit)
	file, err := os.Open(path)
	if err != nil {
		return false, false, err
	}
	defer func() { _ = file.Close() }()
	r := bufio.NewReaderSize(file, 256<<10)
	for {
		if err := ctx.Err(); err != nil {
			return ever, false, err
		}
		if time.Now().After(deadline) {
			return ever, false, context.DeadlineExceeded
		}
		line, err := readFrame(r)
		switch {
		case errors.Is(err, errLongFrame):
			continue
		case errors.Is(err, io.EOF):
			return ever, false, nil
		case err != nil:
			return ever, false, err
		}
		if !namesSchedule(line) {
			continue
		}
		var e struct {
			Type    string          `json:"type"`
			Message json.RawMessage `json:"message"`
		}
		if json.Unmarshal(line, &e) != nil {
			ever = true
			continue
		}
		if e.Type != "assistant" {
			continue
		}
		called, saved := schedules(e.Message)
		if saved {
			return true, true, nil
		}
		ever = ever || called
	}
}

// CheckWakes refuses where StopForArchive would for wakeups that are not
// listed, for s's turn to be left running then.
func (a *Agent) CheckWakes(ctx context.Context, s app.SessionRef) error {
	_, _, err := a.checkWakeups(ctx, s)
	return err
}

// checkWakeups refuses with app.ErrWakesUnknown where s may have wakeups
// scheduled that Claude Code has not listed, as after it was resumed or
// interrupted: a session that never scheduled one has none. It refuses
// with app.ErrWakesDurable where s saved one in its project, which Claude
// Code never lists. It gives the process it asked of and how far what it
// knows went, for stopping to hold both against.
func (a *Agent) checkWakeups(ctx context.Context, s app.SessionRef) (*process, int, error) {
	a.mu.Lock()
	cur := a.procs[s.ID]
	if cur == nil || cur.proc == nil {
		a.mu.Unlock()
		return nil, 0, nil
	}
	p := cur.proc
	a.mu.Unlock()
	p.mu.Lock()
	w := p.wakeups
	p.mu.Unlock()
	switch {
	case w.durable:
		return p, 0, app.ErrWakesDurable
	case w.count > 0:
		return p, w.seen, nil
	case w.called:
		return p, 0, app.ErrWakesUnknown
	case w.known && w.fresh:
		return p, w.seen, nil
	}
	ever, durable, err := everScheduled(ctx, a.TranscriptPath(s))
	switch {
	case durable:
		return p, 0, app.ErrWakesDurable
	case err != nil || ever && !w.known:
		return p, 0, app.ErrWakesUnknown
	}
	return p, w.seen, nil
}
