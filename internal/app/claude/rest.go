package claude

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/internal/agentprocess"
)

// adoptTimeout bounds taking on each process an earlier Node left resting.
const adoptTimeout = 2 * time.Second

// Detach stops as Close does, but lets go of each Claude Code between
// turns with work in flight, for the next Node to take on: one with
// subagents or commands at work in the background carries on with them,
// and begins a turn on its own when they end; one that began a turn on its
// own carries on with it; one with a wakeup scheduled wakes as it is due.
// Those with nothing to do end, so that none outlives the Node that
// started it.
func (a *Agent) Detach() { a.stop(true) }

// Close stops every Claude Code, letting idle ones finish writing. Those
// whose turns the Node left running were let go of already.
func (a *Agent) Close() { a.stop(false) }

// PrepareDetach asks, while the Node can still answer, which sessions at
// rest may have background tasks running, for Detach to let go of.
func (a *Agent) PrepareDetach() {
	a.mu.Lock()
	var ids []string
	for id, cur := range a.procs {
		if cur.proc != nil && cur.proc.isResting() {
			ids = append(ids, id)
		}
	}
	a.mu.Unlock()
	handover := map[string]bool{}
	for _, id := range ids {
		if !a.noTasks(id) {
			handover[id] = true
		}
	}
	a.mu.Lock()
	a.handover = handover
	a.mu.Unlock()
}

func (a *Agent) stop(detach bool) {
	a.mu.Lock()
	a.closing = true
	for _, flight := range a.openingFlights {
		flight.cancel()
	}
	if a.keptTimer != nil {
		a.keptTimer.Stop()
		a.keptTimer = nil
	}
	procs := a.procs
	a.procs = nil
	handover := a.handover
	busyWith := map[string]bool{}
	for id, cur := range procs {
		if cur.proc != nil && cur.ending == nil {
			busyWith[id] = !settled(cur) || waking(cur)
		}
	}
	a.mu.Unlock()
	var wg sync.WaitGroup
	for id, cur := range procs {
		p := cur.proc
		switch {
		case cur.ending != nil:
			// Being ended already.
			wg.Go(func() { <-cur.ending })
		case p == nil:
		case detach && p.alive() && (p.isOutstanding() || p.isResting() && (busyWith[id] || a.handedOver(handover, id))):
			wg.Go(p.detach)
		default:
			wg.Go(func() { p.close() })
		}
	}
	wg.Wait()
	a.openingWG.Wait()
	a.closeAllRuns()
	// Settles holds' first use, so that its directory is seen here.
	a.holdsOnce.Do(func() {})
	if a.Holds == "" && a.holdsDir != "" {
		_ = os.RemoveAll(a.holdsDir)
	}
}

// handedOver says whether session id may have background tasks running,
// as handover says or, asked for none, as tasked says now.
func (a *Agent) handedOver(handover map[string]bool, id string) bool {
	if handover != nil {
		return handover[id]
	}
	return !a.noTasks(id)
}

// adoptResting takes on the Claude Codes an earlier Node left between
// turns, telling woke of any that began a turn on its own since; how it
// let go of them, orderly or not, says nothing of the work they carry, so
// each is kept until the retire loop finds that work done. Those an
// earlier Node left in a turn are left for Reattach.
func (a *Agent) adoptResting(ctx context.Context) {
	dir, err := a.holds()
	if err != nil {
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		path := filepath.Join(dir, e.Name())
		if strings.HasSuffix(e.Name(), sessionFile) {
			pruneNote(path)
			continue
		}
		// A session's socket is named by its id's hash.
		if b, err := hex.DecodeString(e.Name()); err != nil || len(b) != 8 {
			continue
		}
		// Turns go on meanwhile: one may have this session by now, or come
		// for it at any point from here on.
		if !a.beginAdopting(path) {
			continue
		}
		if a.adoptOne(ctx, path) {
			a.doneAdopting(path)
			continue
		}
		a.markUnlisted(path)
		go a.adoptLater(path, strayEvery, strayTries)
	}
}

// adoptOne takes on the Claude Code held on socket, however many run
// already: left alone it would run on unseen. It says whether that is
// settled, one way or the other; it is not while the holder does not
// answer, or a turn is at it.
func (a *Agent) adoptOne(ctx context.Context, socket string) bool {
	a.mu.Lock()
	adopting := a.adoptingAt(socket)
	a.mu.Unlock()
	if adopting != nil {
		adopting.Lock()
		defer adopting.Unlock()
	}
	a.mu.Lock()
	closing, own := a.closing, a.ownLocked(socket)
	a.mu.Unlock()
	if closing || own {
		return closing
	}
	ctx, cancel := context.WithTimeout(ctx, adoptTimeout)
	defer cancel()
	h, err := agentprocess.Attach(ctx, socket)
	if err != nil {
		return errors.Is(err, agentprocess.ErrNotHeld)
	}
	var k kept
	if json.Unmarshal(h.Tag, &k) != nil || !k.Resting || k.Session == "" {
		h.Release()
		return true
	}
	if want, err := a.socket(k.Session); err != nil || want != socket {
		h.Release()
		return true
	}
	// One an earlier version started has none.
	noteSession(socket, k.Session)
	a.mu.Lock()
	if a.closing || a.procs[k.Session] != nil {
		closing := a.closing
		a.mu.Unlock()
		h.Release()
		return closing
	}
	if a.procs == nil {
		a.procs = map[string]*session{}
	}
	p := adopt(h)
	p.accountReported = true
	a.procs[k.Session] = &session{proc: p, used: time.Now(), retire: true}
	a.watchWoken(app.SessionRef{ID: k.Session}, p)
	a.retireOnExit(p)
	// A turn takes it only once what its holder replayed has been read.
	go p.read(h.Output())
	a.mu.Unlock()
	a.startRetiring()
	return true
}

// Processes gives each Claude Code running now, by session id, with the
// provider it was started with, whether it carries an earlier Node's work,
// whether it lists background tasks and when it is to wake the session; and
// those an earlier Node left that are not taken on.
func (a *Agent) Processes(context.Context) (map[string]app.Process, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := map[string]app.Process{}
	a.straysLocked(out)
	for id, cur := range a.procs {
		if cur.proc != nil && cur.proc.alive() {
			cur.proc.mu.Lock()
			provider := providerOf(cur.proc.provider)
			cur.proc.mu.Unlock()
			row := app.Process{Pid: cur.proc.h.Pid, Provider: provider, ProviderKnown: true, Carries: cur.retire && !settled(cur), Tasks: cur.proc.hasTasks()}
			never := cur.proc.wakesNow(&row)
			row.Idle = never && !cur.busy && cur.ending == nil && settled(cur)
			out[id] = row
		}
	}
	return out, nil
}
