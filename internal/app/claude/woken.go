package claude

import (
	"context"
	"fmt"
	"os"

	"github.com/openvandra/vandra/internal/app"
)

// Woken has woke told the sessions whose Claude Code begins a turn on its
// own, as on news that a background task ended.
func (a *Agent) Woken(woke func(id string)) {
	a.mu.Lock()
	a.woke = woke
	a.mu.Unlock()
	// Those an earlier Node left resting may have begun one meanwhile.
	a.adoptResting(context.Background())
}

// watchWoken has the Agent's woke told as s's Claude Code p begins a turn
// on its own.
func (a *Agent) watchWoken(s app.SessionRef, p *process) {
	id := s.ID
	p.onWoken(func() {
		a.mu.Lock()
		woke := a.woke
		a.mu.Unlock()
		if woke != nil {
			woke(id)
		}
	})
}

// Dormant rules out both a process here and a holder left by an earlier
// Node, including one not yet adopted. A resting process can wake itself.
func (a *Agent) Dormant(ctx context.Context, s app.SessionRef) bool {
	socket, err := a.socket(s.ID)
	if err != nil {
		return false
	}
	a.mu.Lock()
	if cur := a.procs[s.ID]; cur != nil && !cur.busy && cur.ending == nil && cur.proc != nil && !cur.proc.alive() && ctx.Err() == nil {
		// EOF alone can also mean a lost connection to a surviving holder.
		// Only a confirmed exit lets us release its socket here.
		select {
		case <-cur.proc.h.Done():
			if _, lost := cur.proc.h.Exit(); lost == nil {
				cur.busy, cur.ending = true, make(chan struct{})
				a.mu.Unlock()
				_ = a.finish(s.ID, cur)
				a.mu.Lock()
			}
		default:
		}
	}
	defer a.mu.Unlock()
	if cur := a.procs[s.ID]; cur != nil && (cur.busy || cur.ending != nil || cur.proc != nil && cur.proc.alive()) {
		return false
	}
	_, err = os.Lstat(socket)
	return os.IsNotExist(err) && ctx.Err() == nil
}

// Awake says whether s's Claude Code began a turn on its own that no turn
// follows.
func (a *Agent) Awake(s app.SessionRef) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	cur := a.procs[s.ID]
	return cur != nil && !cur.busy && cur.proc != nil && cur.proc.alive() && cur.proc.isAwake()
}

// FollowWoken follows the turn s's Claude Code began on its own, from its
// first frame.
func (a *Agent) FollowWoken(ctx context.Context, s app.SessionRef, out app.Output) error {
	a.mu.Lock()
	cur := a.procs[s.ID]
	if cur == nil || cur.busy || cur.proc == nil || !cur.proc.alive() {
		a.mu.Unlock()
		return app.ErrNoTurn
	}
	cur.busy = true
	p := cur.proc
	a.mu.Unlock()
	defer a.release(s)
	frames, commands, owed, stop := p.listen()
	defer stop()
	if owed == 0 {
		return app.ErrNoTurn
	}
	if sent := p.takeRecovered(); sent != nil {
		// A turn an earlier Node left running, which the Node could not
		// follow again: followed as Reattach would have.
		return a.followAgain(ctx, s, out, p, frames, commands, *sent)
	}
	p.takeSteers()
	p.working()
	if commands != nil {
		if err := out.Commands(commands); err != nil {
			return err
		}
	}
	// A turn it began on its own answers for no execution receipt.
	if err := a.forget(s); err != nil {
		return err
	}
	// What a Node attaching later catches up on starts here; the frames
	// before are this Node's alone.
	p.markWoken(true)
	if err := p.h.Mark(); err != nil {
		p.kill()
		return fmt.Errorf("claude: %w", err)
	}
	stopServing := p.serve(ctx, out, nil)
	defer stopServing()
	p.mu.Lock()
	mode := p.mode
	p.mu.Unlock()
	t := newTurn(ctx, p, out, mode, s.Native)
	err := a.follow(t, s, frames)
	a.ended(ctx, s, err)
	p.rest(err)
	return err
}
