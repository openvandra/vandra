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
// list to a Stop hook, as each of its turns completes.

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
	count  int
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
	p.wakeups.take(in.Work.Crons)
}

// wakeup is one of those Claude Code lists.
type wakeup struct {
	Schedule string `json:"schedule"`
	Next     int64  `json:"next_fire_at"`
}

// take takes the list Claude Code gave. None, or one in another shape, as
// from an older release, leaves what is scheduled unknown.
func (w *wakeups) take(crons *[]wakeup) {
	w.seen++
	w.known, w.called = crons != nil, false
	if !w.known {
		return
	}
	w.count, w.next, w.schedule = len(*crons), 0, ""
	for _, c := range *crons {
		if c.Next > 0 && (w.next == 0 || c.Next < w.next) {
			w.next = c.Next
		}
		if w.schedule == "" && len(c.Schedule) <= maxSchedule {
			w.schedule = c.Schedule
		}
	}
}

// scheduling notes that Claude Code scheduled something: until its next
// Stop hook, which an interrupted turn never gets to, what is not known.
func (p *process) scheduling() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.wakeups.known, p.wakeups.called = false, true
	p.wakeups.seen++
}

// wakesNow says when p is to wake its session, empty if not known to.
func (p *process) wakesNow() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.wakeups.text(time.Now())
}

// schedules says whether message, an assistant's, calls a tool that
// schedules a wakeup. One that cannot be read and names the tool may.
func schedules(message []byte) bool {
	if !namesSchedule(message) {
		return false
	}
	var m struct {
		Content []struct {
			Type string `json:"type"`
			Name string `json:"name"`
		} `json:"content"`
	}
	if json.Unmarshal(message, &m) != nil {
		return true
	}
	for _, c := range m.Content {
		if c.Type == "tool_use" && (c.Name == "CronCreate" || c.Name == "ScheduleWakeup") {
			return true
		}
	}
	return false
}

func namesSchedule(b []byte) bool {
	return bytes.Contains(b, []byte("CronCreate")) || bytes.Contains(b, []byte("ScheduleWakeup"))
}

// everScheduled says whether the transcript at path shows the session
// ever scheduling a wakeup.
func everScheduled(ctx context.Context, path string) (bool, error) {
	file, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer func() { _ = file.Close() }()
	r := bufio.NewReaderSize(file, 256<<10)
	for {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		line, err := readFrame(r)
		switch {
		case errors.Is(err, errLongFrame):
			continue
		case errors.Is(err, io.EOF):
			return false, nil
		case err != nil:
			return false, err
		}
		if !namesSchedule(line) {
			continue
		}
		var e struct {
			Type    string          `json:"type"`
			Message json.RawMessage `json:"message"`
		}
		if json.Unmarshal(line, &e) != nil || e.Type == "assistant" && schedules(e.Message) {
			return true, nil
		}
	}
}

// CheckWakes refuses with app.ErrWakesUnknown where StopForArchive would,
// for s's turn to be left running then.
func (a *Agent) CheckWakes(ctx context.Context, s app.SessionRef) error {
	_, _, err := a.checkWakeups(ctx, s)
	return err
}

// checkWakeups refuses with app.ErrWakesUnknown where s may have wakeups
// scheduled that Claude Code has not listed, as after it was resumed or
// interrupted: a session that never scheduled one has none. It gives the
// process it asked of and how far what it knows went, for stopping to hold
// both against.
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
	if w.known || w.count > 0 {
		return p, w.seen, nil
	}
	if w.called {
		return p, 0, app.ErrWakesUnknown
	}
	if ever, err := everScheduled(ctx, a.TranscriptPath(s)); ever || err != nil {
		return p, 0, app.ErrWakesUnknown
	}
	return p, w.seen, nil
}
