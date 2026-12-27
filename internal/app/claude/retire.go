package claude

import "time"

// retireEvery is how often the Claude Codes at rest are looked at: to
// learn since when each is known to have no background tasks, and to end
// those taken on from an earlier Node whose work is done. A variable for
// tests.
var retireEvery = 15 * time.Second

// retireQuiet is how long a Claude Code must have been known to have no
// background tasks, and have written nothing, for it to count as having
// no work of its own: news of a task's end wakes it a moment after the
// task is seen to end, however long the task was silent. A variable for
// tests.
var retireQuiet = 30 * time.Second

// settled says whether cur's process shows no work of its own: it has
// ended, or is at rest with no turn begun on its own, its session known
// to have no tasks and Claude Code listing none, it silent for
// retireQuiet, and what its holder replayed read, where that can be
// known. Called with a.mu held.
func settled(cur *session) bool {
	p := cur.proc
	if !p.alive() {
		return true
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	done := !p.awake && !p.outstanding && !p.tasks && p.quietFor() >= retireQuiet &&
		!cur.doneSince.IsZero() && time.Since(cur.doneSince) >= retireQuiet &&
		(p.caughtUpNow() || p.replayUnknown)
	if done {
		p.taskGrace = false
	}
	return done
}

// startRetiring runs retireLoop, unless it runs.
func (a *Agent) startRetiring() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.startRetiringLocked()
}

func (a *Agent) startRetiringLocked() {
	if a.retiring || a.closing {
		return
	}
	if a.retirePoke == nil {
		a.retirePoke = make(chan struct{}, 1)
	}
	a.retiring = true
	go a.retireLoop(retireEvery, a.retirePoke)
}

// pokeRetireLocked has the retire loop look again soon, starting it if it
// does not run; called with a.mu held.
func (a *Agent) pokeRetireLocked() {
	a.startRetiringLocked()
	select {
	case a.retirePoke <- struct{}{}:
	default:
	}
}

// retireLoop looks at the Claude Codes at rest every every, and when
// poked, as retireDone does, until none is left or the Agent closes.
func (a *Agent) retireLoop(every time.Duration, poke <-chan struct{}) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-t.C:
		case <-poke:
		}
		if !a.retireDone() {
			return
		}
	}
}

// retireDone learns, for each Claude Code at rest, since when its session
// is known to have no background tasks, and ends those taken on from an
// earlier Node that have settled, but for those with a wakeup scheduled,
// which stay as any this Node started; it says whether any is left to look at
// again. One is marked as ending before it is, so that no turn takes it
// meanwhile, and a turn waits for it to end before starting another.
func (a *Agent) retireDone() bool {
	a.mu.Lock()
	if a.closing || len(a.procs) == 0 {
		a.retiring = false
		a.mu.Unlock()
		return false
	}
	var resting []string
	for id, cur := range a.procs {
		if !cur.busy && cur.ending == nil && cur.proc != nil {
			resting = append(resting, id)
		}
	}
	a.mu.Unlock()
	for _, id := range resting {
		none := a.noTasks(id)
		a.mu.Lock()
		cur := a.procs[id]
		if cur == nil || cur.busy || cur.ending != nil || cur.proc == nil {
			a.mu.Unlock()
			continue
		}
		switch {
		case !none:
			cur.doneSince = time.Time{}
		case cur.doneSince.IsZero():
			cur.doneSince = time.Now()
		}
		done := !a.closing && cur.retire && settled(cur)
		kept := done && waking(cur)
		settles := a.settles
		switch {
		case kept:
			// Only what it scheduled is left: it is this Node's own now.
			cur.retire = false
		case done:
			cur.busy, cur.ending = true, make(chan struct{})
		}
		a.mu.Unlock()
		switch {
		case kept && settles != nil:
			settles(id)
		case done && !kept:
			_ = a.finish(id, cur)
		}
	}
	return true
}

// Settles keeps settles, to tell the sessions whose Claude Code an earlier
// Node left has ended or is known done with its work: as the retire loop
// ends it, or it is stopped.
func (a *Agent) Settles(settles func(id string)) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.settles = settles
}

// retireOnExit has the retire loop look at p, taken on from an earlier
// Node, as soon as it exits, rather than at its next round.
func (a *Agent) retireOnExit(p *process) {
	go func() {
		<-p.done
		a.mu.Lock()
		defer a.mu.Unlock()
		if !a.closing {
			a.pokeRetireLocked()
		}
	}()
}
