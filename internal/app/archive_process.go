package app

import (
	"context"
	"errors"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
)

// ArchiveStopper must check for autonomous turns and tasks atomically
// with claiming the process for shutdown.
type ArchiveStopper interface {
	StopForArchive(context.Context, SessionRef) error
}

const (
	archiveChanging    = "The session or its process changed. Wait for it to settle and retry."
	archiveWorking     = "The session has work in progress or queued. Let it finish or pause the queue and retry."
	archiveBackground  = "The session has background work. Let tasks including Monitors finish or stop them and retry."
	archiveUnknown     = "Cannot confirm the background task status. Wait for the transcript and process information to load and retry."
	archiveLoading     = "The agent is still loading or reloading. Wait for it to finish and retry."
	archiveTimeout     = "Timed out checking or stopping the session process. Retry archiving when it settles."
	archiveUnsupported = "This plugin cannot check or stop the process safely. Update the plugin to support safe archiving."
)

// archiveLimit bounds checking and stopping the processes of all the
// sessions of an archive; a variable for tests.
var archiveLimit = 10 * time.Second

func archiveRefusal(reason string) error {
	return &state.Rejection{Code: codeNotIdle, Message: reason}
}

type archiveCandidate struct {
	session *apppb.Session
	gen     *generation
	held    *lease
	reason  string
	stopped bool
}

func (a *App) reserveArchive(tx state.Tx, session *apppb.Session) (*archiveCandidate, error) {
	candidate := &archiveCandidate{session: session}
	busy, err := archiveWork(tx, session)
	if busy || err != nil {
		candidate.reason = archiveWorking
		return candidate, err
	}
	gen, reason := a.archiveAgent(session.Agent)
	candidate.gen = gen
	if reason != "" {
		candidate.reason = reason
		return candidate, nil
	}
	if a.stopAsked(session.Id) || a.stopBusy(session.Id) {
		candidate.reason = archiveChanging
		return candidate, nil
	}
	if gen == nil || !gen.canWake {
		return candidate, nil
	}
	held, _ := a.gens.tryAcquire(session.Agent)
	if held == nil {
		candidate.reason = archiveChanging
		return candidate, nil
	}
	a.mu.Lock()
	if held.generation != gen || a.active[session.Id] != nil {
		a.mu.Unlock()
		held.release()
		candidate.reason = archiveChanging
		return candidate, nil
	}
	a.archiving[session.Id] = true
	a.mu.Unlock()
	candidate.held = held
	return candidate, nil
}

func (a *App) releaseArchive(plan map[string]*archiveCandidate) {
	for id, candidate := range plan {
		if candidate.held == nil {
			continue
		}
		a.releaseArchiveSession(id, candidate.held)
		if candidate.stopped {
			a.pokeProcesses()
		}
	}
}

func (a *App) releaseArchiveSession(id string, held *lease) {
	held.release()
	a.mu.Lock()
	delete(a.archiving, id)
	a.mu.Unlock()
	a.touch(id)
}

func (a *App) archiveTasks(session *apppb.Session) string {
	if len(session.Background) != 0 || anyRunning(subagentsNow(session.Subagents, session.Background, session)) {
		return archiveBackground
	}
	// taskState includes the previous display pass, which can still show
	// foreground subagents of a just-cancelled turn. Use the idle row now.
	tasks, subs, indexed := a.transcripts.tasks(session.Id)
	if !indexed {
		a.readTasksSoon(session.Id)
		return archiveUnknown
	}
	if len(tasks) == 0 && !anyRunning(subagentsNow(subs, tasks, session)) {
		return ""
	}
	if tasked, known := a.taskState(session.Id); tasked || !known {
		return archiveBackground
	}
	return ""
}

func (a *App) prepareArchives(ctx context.Context, listed []*apppb.Session, plan map[string]*archiveCandidate) error {
	ctx, cancel := context.WithTimeout(ctx, archiveLimit)
	defer cancel()
	a.prepareArchiveGroup(ctx, listed[:1], plan)
	root := plan[listed[0].Id]
	if root.reason != "" {
		return archiveRefusal(root.reason)
	}
	a.prepareArchiveGroup(ctx, listed[1:], plan)
	return nil
}

func (a *App) prepareArchiveGroup(ctx context.Context, pending []*apppb.Session, plan map[string]*archiveCandidate) {
	// The unbuffered handoff gives the lease back only if the caller is
	// still waiting. A late RPC owns its reservation through cleanup.
	ready := make(chan archiveCandidate)
	active := 0
	for len(pending) > 0 || active > 0 {
		for active < 4 && len(pending) > 0 {
			candidate := plan[pending[0].Id]
			pending = pending[1:]
			if candidate.held == nil {
				continue
			}
			work := *candidate
			candidate.reason = archiveTimeout
			if ctx.Err() != nil {
				continue
			}
			// It works on its copy, so the lease changes hands only once
			// it is known to run.
			begun := a.turns.begin(func() {
				if ctx.Err() == nil {
					work.reason = a.prepareArchive(ctx, &work)
				}
				select {
				case ready <- work:
				case <-ctx.Done():
					a.releaseArchiveSession(work.session.Id, work.held)
					a.pokeProcesses()
				}
			})
			if begun {
				candidate.held = nil
				active++
			}
		}
		if active == 0 {
			return
		}
		select {
		case result := <-ready:
			active--
			if ctx.Err() != nil {
				result.reason = archiveTimeout
			}
			*plan[result.session.Id] = result
		case <-ctx.Done():
			for _, session := range pending {
				if candidate := plan[session.Id]; candidate.held != nil {
					candidate.reason = archiveTimeout
				}
			}
			return
		}
	}
}

func (a *App) prepareArchive(ctx context.Context, candidate *archiveCandidate) string {
	agent, session := candidate.held.Agent, candidate.session
	dormancy, ok := as[Dormancy](agent)
	if !ok {
		return archiveUnsupported
	}
	reference := ref(session)
	// Claude is the only shipped Waker. Its notifications come from its
	// process stream, including a stream resumed through a holder. With
	// both gone, unfinished transcript entries cannot wake the session.
	if dormancy.Dormant(ctx, reference) {
		return ""
	}
	stopper, canStop := as[ArchiveStopper](agent)
	running, canList := as[Running](agent)
	if !canStop || !canList {
		return archiveUnsupported
	}
	if ctx.Err() != nil {
		return archiveTimeout
	}
	if reason := a.archiveTasks(session); reason != "" {
		return reason
	}
	processes, err := running.Processes(ctx)
	process, exists := processes[session.Id]
	if err != nil || !exists || process.Carries {
		return archiveUnknown
	}
	if process.Tasks {
		return archiveBackground
	}
	if process.Wakes != "" {
		return archiveWakes(process.Wakes)
	}
	if ctx.Err() != nil {
		return archiveChanging
	}
	a.mu.Lock()
	if _, asked := a.stopAsks[session.Id]; asked || len(a.stopAsks)+len(a.stopping) >= maxStops {
		a.mu.Unlock()
		return archiveChanging
	}
	a.stopping[session.Id] = stopAsk{}
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		delete(a.stopping, session.Id)
		a.mu.Unlock()
	}()
	switch err := stopper.StopForArchive(ctx, reference); {
	case errors.Is(err, ErrWakesUnknown):
		return archiveWakesUnknown
	case errors.Is(err, ErrWakesDurable):
		return archiveWakesDurable
	case err != nil:
		return archiveChanging
	}
	candidate.stopped = true
	if ctx.Err() != nil {
		return archiveTimeout
	}
	if !dormancy.Dormant(ctx, reference) {
		return archiveChanging
	}
	return ""
}

func (a *App) recheckArchive(tx state.Tx, session *apppb.Session, candidate *archiveCandidate) (string, error) {
	if candidate == nil || candidate.session.Turns != session.Turns || candidate.session.Native != session.Native {
		return archiveChanging, nil
	}
	if candidate.reason != "" {
		return candidate.reason, nil
	}
	gen, reason := a.archiveAgent(session.Agent)
	if reason != "" {
		return reason, nil
	}
	if gen != candidate.gen || a.stopAsked(session.Id) || candidate.held == nil && a.stopBusy(session.Id) {
		return archiveChanging, nil
	}
	if busy, err := archiveWork(tx, session); busy || err != nil {
		return archiveWorking, err
	}
	return "", nil
}
