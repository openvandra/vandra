package app

import (
	"context"
	"errors"
	"log/slog"

	"github.com/openvandra/keywire/go/state"
)

// With memory short, a process that nothing is lost with goes before one
// kept for its wakeups: its session's next turn starts another.

func idleProcess(p Process) bool { return p.Idle && p.Wakes == "" && !p.Tasks && !p.Carries }

// spareIdle asks to stop the one of idle longest without a turn that has
// nothing to lose, and says how many it asked: none where there is none,
// or none was found in the time there is to look.
func (a *App) spareIdle(ctx context.Context, idle []atRest) (int, error) {
	idle, _, err := a.resting(ctx, idle)
	if err != nil {
		return 0, err
	}
	looking, cancel := context.WithTimeout(ctx, processesEvery)
	defer cancel()
	for _, w := range idle {
		if err := losesNoWakes(looking, w.agent, w.ref); err != nil {
			continue
		}
		err := a.srv.Update(ctx, func(tx state.Tx) error {
			if _, err := a.stoppable(tx, w.id); err != nil {
				return err
			}
			return a.askStop(w.id, stopAsk{idleOnly: true, spare: true})
		})
		switch {
		case errors.Is(err, errRoomStops):
			return 0, nil
		case err != nil:
			slog.Info("an idle process is kept though memory is short", "session", w.id, "error", err)
		default:
			return 1, nil
		}
	}
	return 0, nil
}

// losesNoWakes refuses where s may have scheduled wakeups its agent does
// not list, as those saved in its project by a process before this one.
func losesNoWakes(ctx context.Context, agent Agent, s SessionRef) error {
	checker, ok := as[WakesChecker](agent)
	if !ok {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, wakesLimit)
	defer cancel()
	return checker.CheckWakes(ctx, s)
}

// stopIdle stops session id's process if it still has nothing to lose.
func (a *App) stopIdle(ctx context.Context, id string, l *lease) error {
	st, stops := as[Stopping](l.Agent)
	running, lists := as[Running](l.Agent)
	if !stops || !lists {
		return nil
	}
	still, _, err := a.resting(ctx, []atRest{{id: id, agent: l.Agent}})
	if err != nil || len(still) == 0 {
		return err
	}
	if err := losesNoWakes(ctx, l.Agent, still[0].ref); err != nil {
		return err
	}
	// Asked last, to have what was listed meanwhile.
	procs, err := processesSoon(ctx, running)
	if err != nil || !idleProcess(procs[id]) {
		return err
	}
	slog.Info("an idle process is stopped as memory is short", "session", id)
	return st.StopSession(ctx, still[0].ref)
}
