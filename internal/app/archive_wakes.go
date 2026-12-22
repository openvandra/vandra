package app

import (
	"context"
	"errors"

	"github.com/Bowl42/keywire/go/state"
)

// ErrWakesUnknown says an agent cannot tell whether wakeups a session
// scheduled in its process are still to come.
var ErrWakesUnknown = errors.New("the session's scheduled wakeups are not known")

const (
	archiveWakesUnknown = "Cannot confirm whether the session's scheduled wakeups are still pending. Send it a message to refresh them, or stop its process, then retry."
	archiveWatches      = "The session has watches or timers that archiving it would delete. Let them finish or remove them, or archive it on its own."
)

// archiveWakes refuses a session whose process is to wake it. Stopping
// the process loses the wakeups, which is for a person to choose.
func archiveWakes(when string) string {
	return "The session has scheduled wakeups (" + truncate(when, 60) + "). Let them finish, have it cancel them, or stop its process to drop them, then retry."
}

// knownWakes says when session id's process is to wake it, empty where
// that is not known. It asks the agent, so not within a transaction.
func (a *App) knownWakes(ctx context.Context, id string) string {
	ctx, cancel := context.WithTimeout(ctx, processesAsk)
	defer cancel()
	var agent string
	if err := a.update(ctx, func(tx state.Tx) error {
		s, err := loadSession(tx, id)
		agent = s.GetAgent()
		return err
	}); err != nil {
		return ""
	}
	held, _ := a.gens.tryAcquire(agent)
	if held == nil {
		return ""
	}
	defer held.release()
	running, ok := as[Running](held.Agent)
	if !ok {
		return ""
	}
	processes, err := running.Processes(ctx)
	if err != nil {
		return ""
	}
	return processes[id].Wakes
}
