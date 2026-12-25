package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
)

// A process at rest with a wakeup scheduled is kept, as the wakeup ends
// with it. How many are is bounded here rather than by their agent: one is
// stopped only once its session says so, for its user to find.

const (
	// Kept are one for each GiB of memory, at least minWaking and at most
	// maxWaking. A Claude Code at rest was measured at 77 MiB at the
	// median, so that they take a twelfth of the memory or so.
	minWaking = 32
	maxWaking = 128
	// wakingRoom is how many processes there may be of all kinds before
	// those kept give way: an agent runs 128, and refuses a turn past them.
	wakingRoom = 112
	// Memory is short with less than shortMemory of it available, twice
	// what is critical (criticalMemory) and less than what clients warn at,
	// or with swap growing fast, for shortSamples samples on end: half a
	// minute. They are counted anew for each process stopped, so that what
	// stopping it gave back is seen first.
	shortMemory  = .10
	shortSamples = 3
)

// wakingMost is how many processes may be kept for their wakeups alone on
// a machine with memory bytes, 0 where that cannot be read, beside others.
func wakingMost(memory uint64, others int) int {
	most := min(max(int(memory>>30), minWaking), maxWaking)
	return max(min(most, wakingRoom-others), 0)
}

// memoryShort tells from one sample to the next whether memory has been
// short for long enough to stop a process.
type memoryShort struct {
	swap  swapWindow
	short int
}

func (m *memoryShort) sample(r *apppb.MachineResources) bool {
	m.swap.record(r)
	if r.RapidSwapGrowthBytes == nil && !memoryBelow(r, shortMemory) {
		m.short = 0
		return false
	}
	m.short++
	return m.short >= shortSamples
}

// wakesLoop keeps the processes kept for their wakeups within bounds,
// until ctx ends.
func (a *App) wakesLoop(ctx context.Context) {
	var memory memoryShort
	t := time.NewTicker(processesEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if err := a.settleWakeStops(ctx); err != nil && ctx.Err() == nil {
			slog.Warn("whether processes with wakeups ended is not known", "error", err)
		}
		r := &apppb.MachineResources{SampledMs: time.Now().UnixMilli()}
		readHost(r)
		asked, err := a.trimWaking(ctx, sessionMemory(), memory.sample(r), time.Now())
		if err != nil && ctx.Err() == nil {
			slog.Warn("processes with wakeups scheduled not counted", "error", err)
		}
		if asked > 0 {
			memory.short = 0
		}
	}
}

// atRest is a process with no work known but the wakeups it may have.
type atRest struct {
	id      string
	process Process
	agent   Agent
	// Of its session, once resting has looked.
	ref SessionRef
	ran lastRun
}

func wakingOnly(p Process) bool { return p.Wakes != "" && !p.Tasks && !p.Carries }

// trimWaking asks to stop as many of the processes kept for their wakeups
// alone as are past the most a machine with memory bytes keeps, or one
// with memory short, those of the sessions longest without a turn first.
// For memory alone it is an idle one instead where there is any. It says
// how many it asked.
func (a *App) trimWaking(ctx context.Context, memory uint64, short bool, now time.Time) (asked int, err error) {
	found, idle, others, unsaid := a.wakingNow(ctx)
	if len(found) <= wakingMost(memory, others) && !short {
		return 0, unsaid
	}
	kept, busy, err := a.resting(ctx, found)
	if err != nil {
		return 0, errors.Join(unsaid, err)
	}
	most := wakingMost(memory, others+busy)
	over, why := len(kept)-most, wakesWhy{apppb.WakeupsStopReason_WAKEUPS_STOP_REASON_TOO_MANY, most}
	if over <= 0 && short {
		if asked, err := a.spareIdle(ctx, idle); err != nil || asked > 0 {
			return asked, errors.Join(unsaid, err)
		}
		over, why = 1, wakesWhy{reason: apppb.WakeupsStopReason_WAKEUPS_STOP_REASON_MEMORY}
	}
	for _, w := range kept {
		if asked >= over {
			break
		}
		if wakesSoon(w.process, w.ran, now) {
			continue
		}
		err := a.srv.Update(ctx, func(tx state.Tx) error {
			if _, err := a.stoppable(tx, w.id); err != nil {
				return err
			}
			// Without a turn to say it under, another goes in its place.
			if _, _, err := lastRecord(tx, w.id); err != nil {
				return err
			}
			return a.askStop(w.id, stopAsk{idleOnly: true, wakes: why})
		})
		if errors.Is(err, errRoomStops) {
			// The others are looked at again once these are done.
			break
		}
		if err != nil {
			slog.Info("a process is kept for its wakeups though it should go", "session", w.id, "why", why.reason, "error", err)
			continue
		}
		asked++
	}
	return asked, unsaid
}

// wakingNow are the processes with a wakeup scheduled and no other work
// known, and how many others there are, the idle among them, but for those
// being stopped. An error tells of agents that do not say, whose processes
// are left out.
func (a *App) wakingNow(ctx context.Context) (found, idle []atRest, others int, err error) {
	_, err = a.askProcesses(ctx, func(gen *generation, procs map[string]Process) {
		current := a.gens.currentOf(gen.ID) == gen
		for id, p := range procs {
			switch {
			case a.stopAsked(id) || a.stopBusy(id):
			case current && wakingOnly(p):
				found = append(found, atRest{id: id, process: p, agent: gen.Agent})
			default:
				others++
				if current && idleProcess(p) {
					idle = append(idle, atRest{id: id, process: p, agent: gen.Agent})
				}
			}
		}
	})
	return found, idle, others, err
}

// askProcesses gives use the processes of each agent running. Each has a
// time of its own to answer: one that does not holds up no other. Those
// that do not say are silent, by id, and failed tells why.
func (a *App) askProcesses(ctx context.Context, use func(*generation, map[string]Process)) (silent map[string]bool, failed error) {
	silent = map[string]bool{}
	for _, gen := range a.gens.running() {
		r, ok := as[Running](gen.Agent)
		if !ok {
			continue
		}
		asking, cancel := context.WithTimeout(ctx, processesAsk)
		procs, err := r.Processes(asking)
		cancel()
		if err != nil {
			silent[gen.ID] = true
			failed = errors.Join(failed, fmt.Errorf("agent %s: %w", gen.ID, err))
			continue
		}
		use(gen, procs)
	}
	return silent, failed
}

// resting are those of found whose session has nothing under way that its
// process is needed for, the longest without a turn first; busy counts the
// others.
func (a *App) resting(ctx context.Context, found []atRest) (rest []atRest, busy int, err error) {
	for _, w := range found {
		resting := false
		if err := a.srv.Update(ctx, func(tx state.Tx) error {
			resting = false
			s, err := loadSession(tx, w.id)
			if isNotFound(err) {
				return nil
			}
			if err != nil {
				return err
			}
			latest, _, err := loadTurn(tx, w.id, turnID(s.GetTurns()))
			if err != nil {
				return err
			}
			resting = s.GetRetry() == nil && requireIdleProcess(w.agent, s) == nil
			w.ref, w.ran = ref(s), lastRunOf(s, latest)
			return nil
		}); err != nil {
			return nil, 0, err
		}
		if resting {
			rest = append(rest, w)
		} else {
			busy++
		}
	}
	slices.SortFunc(rest, func(x, y atRest) int {
		return cmp.Or(x.ran.from.Compare(y.ran.from), cmp.Compare(x.id, y.id))
	})
	return rest, busy, nil
}
