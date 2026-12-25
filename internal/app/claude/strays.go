package claude

import (
	"context"
	"log/slog"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/internal/agentprocess"
)

// A stray is a Claude Code whose holder did not answer when it was to be
// taken on. It still runs, and may wake its session: the Node goes on
// trying to take it on, lists it meanwhile, and can stop it.

// strayEvery and strayTries bound trying to take a stray on, a few minutes
// in all: past them it is still listed. Variables for tests.
var (
	strayEvery = 5 * time.Second
	strayTries = 24
)

// stuckOn says whether an earlier try at a holder never came back: then it
// is not tried again but by the user, as few tries may be out. A variable
// for tests.
var stuckOn = agentprocess.Stuck

// stuckGrace is how long a try given up on has to come back, as one does
// that only took too long.
const stuckGrace = time.Second

// sessionFile, beside a holder's socket, names its session, which the
// socket's own name does not tell and a holder that is silent cannot say.
const sessionFile = ".session"

// maxSessionID bounds the session file read.
const maxSessionID = 128

// noteSession leaves id beside socket.
func noteSession(socket, id string) {
	if err := os.WriteFile(socket+sessionFile, []byte(id), 0o600); err != nil {
		slog.Warn("a session's holder is not named", "session", id, "error", err)
	}
}

// sessionOn is the session whose holder serves on socket, empty where none
// was noted, as by an earlier version.
func (a *Agent) sessionOn(socket string) string {
	info, err := os.Stat(socket + sessionFile)
	if err != nil || info.Size() > maxSessionID {
		return ""
	}
	b, err := os.ReadFile(socket + sessionFile)
	if err != nil {
		return ""
	}
	if own, err := a.socket(string(b)); err != nil || own != socket {
		return ""
	}
	return string(b)
}

// pruneNote removes the note at path once its holder has gone; one just
// written is of a holder still starting.
func pruneNote(path string) {
	if _, err := os.Lstat(strings.TrimSuffix(path, sessionFile)); !os.IsNotExist(err) {
		return
	}
	if info, err := os.Stat(path); err == nil && time.Since(info.ModTime()) > time.Minute {
		_ = os.Remove(path)
	}
}

// markStray has session id's Claude Code, held on socket, listed though
// its holder did not answer.
func (a *Agent) markStray(id, socket string) {
	if id == "" {
		slog.Warn("a Claude Code whose holder does not answer cannot be listed: its session is not known", "socket", socket)
		return
	}
	for end := time.Now().Add(stuckGrace); stuckOn(socket); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			slog.Warn("a Claude Code whose holder cannot be reached is not listed yet", "session", id)
			return
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), adoptTimeout)
	defer cancel()
	holder, err := agentprocess.ServerOf(ctx, socket)
	if err != nil {
		slog.Warn("a Claude Code whose holder does not answer cannot be listed", "session", id, "error", err)
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.strays == nil {
		a.strays = map[string]agentprocess.Server{}
	}
	a.strays[id] = holder
}

// adoptLater goes on trying to take on the Claude Code held on socket,
// until it is or has gone.
func (a *Agent) adoptLater(socket string, every time.Duration, tries int) {
	defer a.doneAdopting(socket)
	for range tries {
		time.Sleep(every)
		if stuckOn(socket) {
			continue
		}
		if a.adoptOne(context.Background(), socket) {
			return
		}
		// That one of no known session cannot be was said the first time.
		if a.sessionOn(socket) != "" {
			a.markUnlisted(socket)
		}
	}
}

// markUnlisted has the Claude Code held on socket listed if it is not yet,
// unless it is this Node's own by now.
func (a *Agent) markUnlisted(socket string) {
	id := a.sessionOn(socket)
	a.mu.Lock()
	adopting := a.adoptingAt(socket)
	a.mu.Unlock()
	if adopting != nil {
		adopting.Lock()
		defer adopting.Unlock()
	}
	a.mu.Lock()
	_, listed := a.strays[id]
	// Asking who serves it would take it from this Node's own process.
	skip := listed || a.closing || a.ownLocked(socket)
	a.mu.Unlock()
	if !skip {
		a.markStray(id, socket)
	}
}

// beginAdopting has whatever connects to socket wait for its turn, until
// doneAdopting: a holder serves only the last to connect, so taking on or
// listing the Claude Code there would else cut off a turn's connection. It
// comes before looking whether a session has that Claude Code already: one
// whose turn attaches without waiting has its slot by then, and is seen.
// It says no while closing, or while the same is under way already.
func (a *Agent) beginAdopting(socket string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closing || a.adopting[socket] != nil {
		return false
	}
	if a.adopting == nil {
		a.adopting = map[string]*sync.Mutex{}
	}
	a.adopting[socket] = &sync.Mutex{}
	return true
}

func (a *Agent) doneAdopting(socket string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.adopting, socket)
}

// adoptingAt is what is held while the Claude Code on socket is being taken
// on or listed, nil where neither is: attaching for a turn meanwhile,
// either would take it from the other. Called with a.mu held.
func (a *Agent) adoptingAt(socket string) *sync.Mutex { return a.adopting[socket] }

// attach attaches to the holder on socket for a session with a slot in
// procs, which adoptOne leaves alone.
func (a *Agent) attach(ctx context.Context, socket string) (*agentprocess.Held, error) {
	a.mu.Lock()
	adopting := a.adoptingAt(socket)
	a.mu.Unlock()
	if adopting != nil {
		adopting.Lock()
		defer adopting.Unlock()
	}
	return agentprocess.Attach(ctx, socket)
}

// ownLocked says whether this Node has a process, or is starting or ending
// one, on socket. Called with a.mu held.
func (a *Agent) ownLocked(socket string) bool {
	for id := range a.procs {
		if own, err := a.socket(id); err == nil && own == socket {
			return true
		}
	}
	return false
}

// straysLocked adds those still running to out. What one carries is not
// known. Called with a.mu held.
func (a *Agent) straysLocked(out map[string]app.Process) {
	for id, holder := range a.strays {
		switch {
		case !holder.Running():
			delete(a.strays, id)
		case a.procs[id] == nil:
			out[id] = app.Process{Pid: holder.Pid(), Carries: true}
		}
	}
}
