package app

import (
	"context"
	"errors"
	"time"

	"github.com/openvandra/vandra/internal/apppb"
)

// ErrWakesUnknown says an agent cannot tell whether wakeups a session
// scheduled in its process are still to come.
var ErrWakesUnknown = errors.New("the session's scheduled wakeups are not known")

// ErrWakesDurable says a session saved wakeups in its project, of which
// its agent never tells whether any are left. Only a session with no
// process is free of it.
var ErrWakesDurable = errors.New("the session saved scheduled wakeups in its project")

// WakesChecker is an ArchiveStopper that can tell, while a turn runs too,
// that StopForArchive would refuse with ErrWakesUnknown or ErrWakesDurable.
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
	// archiveWakesDurable is of wakeups that outlive the process: Claude
	// Code has whichever session of the project is open run them.
	archiveWakesDurable = "The session set schedules that are saved in its project, and Vandra cannot see whether any are left. Stop its process first, then archive it. Any that are left stay in the project, for another session there to run."
	archiveWatches      = "The session has watches or timers that archiving it would delete. Let them finish or remove them, or archive it on its own."
)

// archiveWakes refuses a session whose process is to wake it. Stopping
// the process loses the wakeups, which is for a person to choose.
func archiveWakes(when string) string {
	return "The session has scheduled wakeups (" + truncate(when, 60) + "). Let them finish, have it cancel them, or stop its process to drop them, then retry."
}

// wakesRefusal is why session, its turn stopped, could not be archived for
// the wakeups it scheduled: empty with none, or where its agent does not
// tell. It asks the agent, so not within a transaction.
func (a *App) wakesRefusal(ctx context.Context, session *apppb.Session) string {
	ctx, cancel := context.WithTimeout(ctx, wakesLimit)
	defer cancel()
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
	if err := checker.CheckWakes(ctx, ref(session)); errors.Is(err, ErrWakesDurable) {
		return archiveWakesDurable
	} else if err != nil {
		return archiveWakesTurn
	}
	// Asked last, to have what was listed meanwhile.
	processes, err := running.Processes(ctx)
	if err != nil {
		return archiveWakesTurn
	}
	if when := processes[session.Id].Wakes; when != "" {
		return archiveWakes(when)
	}
	return ""
}
