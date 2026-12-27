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

	"github.com/openvandra/vandra/internal/app"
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

// scheduling notes that Claude Code scheduled something, with tools: until
// its next Stop hook, which an interrupted turn never gets to, what is not
// known.
func (p *process) scheduling(tools schedulers) {
	p.mu.Lock()
	defer p.mu.Unlock()
	w := &p.wakeups
	w.known, w.called = false, true
	w.durable = w.durable || tools.Durable
	w.since.Cron, w.since.Self = w.since.Cron || tools.Cron, w.since.Self || tools.Self
	w.seen++
}

// wakesNow has out say when p is to wake its session, as far as known, and
// whether it is known to be never.
func (p *process) wakesNow(out *app.Process) (never bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	out.Wakes = p.wakeups.text(time.Now())
	out.Wakeups, out.MoreWakeups = p.wakeups.scheduled()
	out.WakeupsStale = p.wakeups.count > 0 && !p.wakeups.known
	return p.wakeups.known && p.wakeups.count == 0 && !p.wakeups.durable
}

// waking says whether cur's process has a wakeup or may have scheduled one
// since its last list. Either can be lost when the process ends.
func waking(cur *session) bool {
	p := cur.proc
	if p == nil || !p.alive() {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.wakeups.count > 0 || p.wakeups.called && !p.wakeups.known
}

// schedules says which tools that schedule a wakeup message, an
// assistant's, calls. One that cannot be read and names one may have
// called any.
func schedules(message []byte) (called schedulers) {
	if !namesSchedule(message) {
		return called
	}
	var m struct {
		Content []struct {
			Type  string          `json:"type"`
			Name  string          `json:"name"`
			Input json.RawMessage `json:"input"`
		} `json:"content"`
	}
	if json.Unmarshal(message, &m) != nil {
		return schedulers{Cron: true, Self: true}
	}
	for _, c := range m.Content {
		switch {
		case c.Type != "tool_use":
		case c.Name == "ScheduleWakeup":
			called.Self = true
		case c.Name == "CronCreate":
			called.Cron = true
			var in struct {
				Durable json.RawMessage `json:"durable"`
			}
			if json.Unmarshal(c.Input, &in) == nil {
				// Claude Code takes the word for the value.
				called.Durable = called.Durable || string(in.Durable) == `true` || string(in.Durable) == `"true"`
			}
		}
	}
	return called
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
		called := schedules(e.Message)
		if called.Durable {
			return true, true, nil
		}
		ever = ever || called.any()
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
