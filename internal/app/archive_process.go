package app

import (
	"context"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
)

type ArchiveStopper interface {
	StopForArchive(context.Context, SessionRef) error
}

const (
	archiveChanging   = "The session or its process changed. Wait for it to settle and retry."
	archiveWorking    = "The session has work in progress or queued. Let it finish or pause the queue and retry."
	archiveBackground = "The session has background work. Let tasks including Monitors finish or stop them and retry."
	archiveUnknown    = "Cannot confirm the background task status. Wait for the transcript and process information to load and retry."
)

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
	gen, closing := a.gens.archiveAgent(session.Agent)
	candidate.gen = gen
	if closing || a.stopAsked(session.Id) || a.stopBusy(session.Id) {
		candidate.reason = archiveChanging
		return candidate, nil
	}
	if gen == nil || !gen.canWake {
		return candidate, nil
	}
	if len(session.Background) != 0 || anyRunning(session.Subagents) {
		candidate.reason = archiveBackground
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
		candidate.held.release()
		a.mu.Lock()
		delete(a.archiving, id)
		a.mu.Unlock()
		a.touch(id)
		if candidate.stopped {
			a.pokeProcesses()
		}
	}
}

func (a *App) archiveTasks(id string) string {
	tasked, known := a.taskState(id)
	if !known {
		return archiveUnknown
	}
	if tasked {
		return archiveBackground
	}
	return ""
}

func (a *App) prepareArchive(ctx context.Context, candidate *archiveCandidate) string {
	agent, session := candidate.held.Agent, candidate.session
	dormancy, ok := as[Dormancy](agent)
	if !ok {
		return archiveUnknown
	}
	reference := ref(session)
	if dormancy.Dormant(ctx, reference) {
		return ""
	}
	stopper, canStop := as[ArchiveStopper](agent)
	running, canList := as[Running](agent)
	if !canStop || !canList || ctx.Err() != nil {
		return archiveUnknown
	}
	processes, err := running.Processes(ctx)
	process, exists := processes[session.Id]
	if err != nil || !exists || process.Carries {
		return archiveUnknown
	}
	if process.Tasks {
		return archiveBackground
	}
	if reason := a.archiveTasks(session.Id); reason != "" {
		return reason
	}
	if agentAwake(agent, session) || ctx.Err() != nil {
		return archiveChanging
	}
	a.mu.Lock()
	if _, asked := a.stopAsks[session.Id]; asked || len(a.stopAsks)+len(a.stopping) >= maxStops {
		a.mu.Unlock()
		return archiveChanging
	}
	a.stopping[session.Id] = struct{}{}
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		delete(a.stopping, session.Id)
		a.mu.Unlock()
	}()
	if err := stopper.StopForArchive(ctx, reference); err != nil {
		return archiveChanging
	}
	candidate.stopped = true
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
	gen, closing := a.gens.archiveAgent(session.Agent)
	if closing || gen != candidate.gen || a.stopAsked(session.Id) || candidate.held == nil && a.stopBusy(session.Id) {
		return archiveChanging, nil
	}
	if busy, err := archiveWork(tx, session); busy || err != nil {
		return archiveWorking, err
	}
	if candidate.held != nil && (len(session.Background) != 0 || anyRunning(session.Subagents)) {
		return archiveBackground, nil
	}
	if candidate.stopped {
		return a.archiveTasks(session.Id), nil
	}
	return "", nil
}
