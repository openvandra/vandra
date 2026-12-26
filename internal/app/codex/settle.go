package codex

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/openvandra/vandra/internal/app"
)

// errBusy reports a thread still running a turn that would not end.
var errBusy = errors.New("codex: the thread is still running an earlier turn")

// errForeign reports a thread running a turn not known to be the session's,
// which is never interrupted.
var errForeign = fmt.Errorf("%w: another client may have it open", errBusy)

// errUnnamed reports a thread running a turn app-server does not list.
var errUnnamed = fmt.Errorf("%w, and does not list it", errBusy)

// pollInterval spaces checks of a thread's status while waiting for its
// turn to end, in case the notification saying so was missed.
var pollInterval = time.Second

const (
	// activeTries bounds asking which turn an active thread is running,
	// activeRetry apart.
	activeTries = 5
	activeRetry = 100 * time.Millisecond
)

// findRunning records the turn thread, whose status is not one of rest, may
// be running, and returns it as app-server lists it, by its id alone if it
// lists another; nil if the thread runs none.
func findRunning(ctx context.Context, r *rpc, thread, status string) (*listedTurn, error) {
	find := findActive
	if status == statusErrored {
		find = findErrored
	}
	last, err := find(ctx, r, thread)
	if err != nil {
		return nil, err
	}
	turn, _ := r.activeTurn(thread)
	switch turn {
	case "":
		return nil, nil
	case last.ID:
		return last, nil
	}
	return &listedTurn{ID: turn}, nil
}

// findActive records the turn thread, last seen active, is running, and
// returns the latest turn app-server lists. One whose turn the list does
// not show yet, or shows as another than notifications say, is not one
// running none, or that one: unless it has gone idle since, or its turn is
// told to have ended, it is asked again, then given up on with errUnnamed.
func findActive(ctx context.Context, r *rpc, thread string) (*listedTurn, error) {
	w := r.watch(thread)
	defer r.unwatch(w)
	for try := 1; ; try++ {
		last, err := latest(ctx, r, w)
		if err != nil {
			return nil, err
		}
		agreed := last.Status != "inProgress" || r.setListed(w, last.ID, "")
		if turn, _ := r.activeTurn(thread); turn != "" {
			if agreed {
				return last, nil
			}
		} else if r.sawEnd(w, last) {
			return last, nil
		} else if idle, err := isIdle(ctx, r, thread); err == nil && idle {
			return last, nil
		}
		if try == activeTries {
			return nil, errUnnamed
		}
		if err := pause(ctx, r); err != nil {
			return nil, err
		}
	}
}

// pause waits before app-server is asked again.
func pause(ctx context.Context, r *rpc) error {
	select {
	case <-time.After(activeRetry):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-r.done:
		return r.closedErr()
	}
}

// findErrored records the turn a thread at systemError may be running, and
// returns the latest turn app-server lists. A thread is left at systemError
// by a turn that failed, until the next starts, and by an error its turn
// outlives; a turn running on may then be listed as interrupted, so one
// interrupted is known to have ended only by the time it completed at. A
// list that notifications outdate or contradict, or a turn that cannot be
// recorded, is asked for again, then given up on with errUnnamed: the
// thread is never taken to be at rest.
func findErrored(ctx context.Context, r *rpc, thread string) (*listedTurn, error) {
	w := r.watch(thread)
	defer r.unwatch(w)
	for try := 1; ; try++ {
		last, err := latest(ctx, r, w)
		if err != nil {
			return nil, err
		}
		if r.setLatest(w, last) {
			return last, nil
		}
		if try == activeTries {
			return nil, errUnnamed
		}
		if err := pause(ctx, r); err != nil {
			return nil, err
		}
	}
}

// latest is the turn app-server lists last for w's thread, zero if none.
func latest(ctx context.Context, r *rpc, w *watch) (*listedTurn, error) {
	r.current(w)
	last, err := lastTurn(ctx, r, w.thread)
	if last == nil {
		last = &listedTurn{}
	}
	return last, err
}

// owns says whether turn, of thread running with provider, is known to be
// session s's: on a provider only Vandra defines, started by this Agent for
// s, or given a prompt under s's name. Only such a turn is interrupted.
func (a *Agent) owns(s app.SessionRef, thread, provider string, turn *listedTurn) bool {
	return isVandraProvider(provider) || a.ownsTurn(s.ID, thread, turn.ID) || turn.ownedBy(s.ID)
}

// endRunning ends the turn thread, whose status is not one of rest, may be
// running, if it is s's, and refuses otherwise.
func (a *Agent) endRunning(ctx context.Context, r *rpc, s app.SessionRef, thread, provider, status string) error {
	turn, err := findRunning(ctx, r, thread, status)
	if err != nil || turn == nil {
		return err
	}
	if !a.owns(s, thread, provider, turn) {
		return errForeign
	}
	return settleTurn(ctx, r, thread, turn.ID)
}

// settleForSession ends the turn thread is running, if any, before another
// starts: verified, one found to be s's as the thread was resumed, or one
// that notifications told of since, once it is known to be s's.
func (a *Agent) settleForSession(ctx context.Context, r *rpc, s app.SessionRef, thread, provider, verified string) error {
	if verified != "" {
		return settleTurn(ctx, r, thread, verified)
	}
	turn, _ := r.activeTurn(thread)
	if turn == "" {
		return nil
	}
	if a.owns(s, thread, provider, &listedTurn{ID: turn}) {
		return settleTurn(ctx, r, thread, turn)
	}
	w := r.watch(thread)
	defer r.unwatch(w)
	last, err := latest(ctx, r, w)
	if err != nil {
		return err
	}
	if last.ID == turn && last.maybeOver() {
		over := last.over()
		if !over {
			// Said of one running on past an error too.
			over, _ = isIdle(ctx, r, thread)
		}
		if over {
			r.clearActive(thread, turn)
			if cur, _, ok := r.activeState(thread); !ok || cur != "" {
				return errForeign
			}
			return nil
		}
	} else if last.Status != "inProgress" {
		return errForeign
	}
	// The end of the turn recorded may have been missed, one of s's running
	// since. Were the list the older, the end of its turn was told before:
	// settling then waits until app-server says the thread runs none.
	if !a.owns(s, thread, provider, last) || !r.setListed(w, last.ID, turn) {
		return errForeign
	}
	return settleTurn(ctx, r, thread, last.ID)
}

// settleTurn ends the verified turn thread is still running before another
// starts, since app-server would add the new prompt to that turn. It binds
// turn/interrupt strictly to verified and fails closed with errBusy if a
// different, unverified turn becomes active on thread.
func settleTurn(ctx context.Context, r *rpc, thread, verified string) error {
	// One request at a time: app-server may answer only once the turn ends.
	answers := make(chan error, 1)
	asking := false
	ask := func() {
		asking = true
		go func() { answers <- interruptTurn(r, thread, verified) }()
	}
	deadline := time.After(interruptGrace)
	poll := time.NewTicker(pollInterval)
	defer poll.Stop()
	for first := true; ; first = false {
		cur, changed := r.activeTurn(thread)
		if cur == "" {
			return nil
		}
		if cur != verified {
			return errForeign
		}
		if first {
			ask()
		}
		select {
		case <-changed:
		case err := <-answers:
			asking = false
			if noTurn(err) {
				r.clearActive(thread, verified)
			}
		case <-poll.C:
			status, err := threadStatus(ctx, r, thread)
			if err != nil {
				continue
			}
			if rests, err := resting(status); err == nil && rests {
				r.clearActive(thread, verified)
			} else if status == statusErrored && !asking {
				// Its status does not say when the turn ends, nor do
				// notifications of a thread this connection has not
				// resumed: only asking again does.
				ask()
			}
		case <-deadline:
			return errBusy
		case <-ctx.Done():
			return ctx.Err()
		case <-r.done:
			return r.closedErr()
		}
	}
}

// interrupt asks app-server to end a turn, without waiting for it to.
func interrupt(r *rpc, thread, turn string) {
	go func() { _ = interruptTurn(r, thread, turn) }()
}

func interruptTurn(r *rpc, thread, turn string) error {
	ctx, cancel := context.WithTimeout(context.Background(), interruptGrace)
	defer cancel()
	return r.call(ctx, "turn/interrupt", map[string]any{"threadId": thread, "turnId": turn}, nil)
}

// noTurn says whether err is app-server refusing to interrupt a turn as it
// runs none. Any other refusal, as of a thread running another, says no
// such thing.
func noTurn(err error) bool {
	var refused *rpcError
	return errors.As(err, &refused) && refused.Message == "no active turn to interrupt"
}

const statusErrored = "systemError"

// resting says whether a thread of app-server's status runs no turn, or an
// error for a status missing or unknown. After a systemError one may still
// run: app-server gives it for errors that do not end the turn too.
func resting(status string) (bool, error) {
	switch status {
	case "idle", "notLoaded":
		return true, nil
	case "active", statusErrored:
		return false, nil
	}
	return false, fmt.Errorf("codex: unknown thread status %.40q", status)
}

func isIdle(ctx context.Context, r *rpc, thread string) (bool, error) {
	status, err := threadStatus(ctx, r, thread)
	if err != nil {
		return false, err
	}
	return resting(status)
}

func threadStatus(ctx context.Context, r *rpc, thread string) (string, error) {
	var read struct {
		Thread struct {
			ID     string `json:"id"`
			Status struct {
				Type string `json:"type"`
			} `json:"status"`
		} `json:"thread"`
	}
	ctx, cancel := context.WithTimeout(ctx, pollInterval)
	defer cancel()
	if err := r.call(ctx, "thread/read", map[string]any{"threadId": thread}, &read); err != nil {
		return "", err
	}
	if read.Thread.ID == "" || read.Thread.ID != thread {
		return "", fmt.Errorf("codex: thread/read returned thread %q for %q", read.Thread.ID, thread)
	}
	return read.Thread.Status.Type, nil
}
