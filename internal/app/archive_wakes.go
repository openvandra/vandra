package app

import (
	"context"
	"errors"
	"time"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
)

// ErrWakesUnknown says an agent cannot tell whether wakeups a session
// scheduled in its process are still to come.
var ErrWakesUnknown = errors.New("the session's scheduled wakeups are not known")

// WakesChecker is an ArchiveStopper that can tell, while a turn runs too,
// that StopForArchive would refuse with ErrWakesUnknown.
type WakesChecker interface {
	CheckWakes(context.Context, SessionRef) error
}

// wakesLimit bounds telling whether a session is to wake, a long
// transcript read for it included; a variable for tests.
var wakesLimit = 5 * time.Second

const (
	archiveWakesUnknown = "Cannot confirm whether the session's scheduled wakeups are still pending. Stop its process, or send it a message to refresh them, then retry."
	// archiveWakesTurn is the same of one whose turn runs, and is left to.
	archiveWakesTurn = "Cannot confirm whether the session's scheduled wakeups are still pending, so its turn was not stopped. Archive it once the turn ends, or stop its process first."
	archiveWatches   = "The session has watches or timers that archiving it would delete. Let them finish or remove them, or archive it on its own."
)

// archiveWakes refuses a session whose process is to wake it. Stopping
// the process loses the wakeups, which is for a person to choose.
func archiveWakes(when string) string {
	return "The session has scheduled wakeups (" + truncate(when, 60) + "). Let them finish, have it cancel them, or stop its process to drop them, then retry."
}

// wakesRefusal is why session id, its turn stopped, could not be archived
// for the wakeups it scheduled: empty with none, or where its agent does
// not tell. It asks the agent, so not within a transaction.
func (a *App) wakesRefusal(ctx context.Context, id string) string {
	ctx, cancel := context.WithTimeout(ctx, wakesLimit)
	defer cancel()
	var session *apppb.Session
	if err := a.update(ctx, func(tx state.Tx) (err error) {
		session, err = loadSession(tx, id)
		return err
	}); err != nil {
		if ctx.Err() != nil {
			return archiveWakesTurn
		}
		return ""
	}
	held, _ := a.gens.tryAcquire(session.GetAgent())
	if held == nil {
		return ""
	}
	defer held.release()
	checker, checks := as[WakesChecker](held.Agent)
	running, lists := as[Running](held.Agent)
	if !checks || !lists {
		return ""
	}
	if checker.CheckWakes(ctx, ref(session)) != nil {
		return archiveWakesTurn
	}
	// Asked last, to have what was listed meanwhile.
	processes, err := running.Processes(ctx)
	if err != nil {
		return archiveWakesTurn
	}
	if when := processes[id].Wakes; when != "" {
		return archiveWakes(when)
	}
	return ""
}
