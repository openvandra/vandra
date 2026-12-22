package codex

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Bowl42/vandra/internal/app"
)

// errBusy reports a thread still running a turn that would not end.
var errBusy = errors.New("codex: the thread is still running an earlier turn")

// pollInterval spaces checks of a thread's status while waiting for its
// turn to end, in case the notification saying so was missed.
var pollInterval = time.Second

// isInactiveStatus reports whether status is one of Codex's explicit
// non-active ThreadStatus types. Empty or unknown statuses fail closed.
func isInactiveStatus(status string) bool {
	switch status {
	case "idle", "notLoaded", "systemError":
		return true
	default:
		return false
	}
}

// isTerminalTurnStatus reports whether status is one of Codex's explicit
// finished TurnStatus values. Empty or unknown statuses fail closed.
func isTerminalTurnStatus(status string) bool {
	switch status {
	case "completed", "interrupted", "failed":
		return true
	default:
		return false
	}
}

// findActive returns and records the inProgress turn thread is running, as
// app-server lists it, or "" if none.
func findActive(ctx context.Context, r *rpc, thread string) (string, error) {
	var page struct {
		Data []struct {
			ID     string `json:"id"`
			Status string `json:"status"`
		} `json:"data"`
	}
	err := r.call(ctx, "thread/turns/list", map[string]any{
		"threadId": thread, "limit": 1, "sortDirection": "desc", "itemsView": "notLoaded",
	}, &page)
	if err != nil {
		return "", err
	}
	if len(page.Data) == 1 && page.Data[0].Status == "inProgress" && page.Data[0].ID != "" {
		turn := page.Data[0].ID
		if !r.setActiveIfUnchanged(thread, turn) {
			return "", fmt.Errorf("%w: another client may have it open", errBusy)
		}
		return turn, nil
	}
	return "", nil
}

// findActiveForSession verifies and records the active turn reported by
// thread/resume only when it can be confirmed to belong to session s (a
// Vandra-only provider, a turn started by this Agent for s, or a turn tagged
// with s's clientUserMessageId prefix). Contradictory active evidence (empty
// or non-inProgress turn list) or unverified non-Vandra turns fail closed with
// errBusy rather than proceeding or interrupting.
func (a *Agent) findActiveForSession(ctx context.Context, r *rpc, s app.SessionRef, thread, provider string) (string, error) {
	last, err := lastTurn(ctx, r, thread)
	if err != nil {
		return "", err
	}
	if last == nil || last.Status != "inProgress" || last.ID == "" {
		return "", fmt.Errorf("%w: another client may have it open", errBusy)
	}
	if !strings.HasPrefix(provider, providerPrefix) && !a.ownsTurn(s.ID, thread, last.ID) && !last.ownedBy(s.ID) {
		return "", fmt.Errorf("%w: another client may have it open", errBusy)
	}
	if !r.setActiveIfUnchanged(thread, last.ID) {
		return "", fmt.Errorf("%w: another client may have it open", errBusy)
	}
	return last.ID, nil
}

// settleForSession settles an active turn on thread only after verifying it
// belongs to session s, binding turn/interrupt strictly to that verified turn
// id and refusing with errBusy if another turn takes over.
func (a *Agent) settleForSession(ctx context.Context, r *rpc, s app.SessionRef, thread, provider, verified string) error {
	if verified != "" {
		return settleTurn(ctx, r, thread, verified)
	}
	turn, _ := r.activeTurn(thread)
	if turn == "" {
		return nil
	}
	if strings.HasPrefix(provider, providerPrefix) || a.ownsTurn(s.ID, thread, turn) {
		return settleTurn(ctx, r, thread, turn)
	}
	last, err := lastTurn(ctx, r, thread)
	if err != nil {
		return err
	}
	if last != nil && last.ID == turn && isTerminalTurnStatus(last.Status) {
		r.clearActive(thread, turn)
		if cur, _, ok := r.activeState(thread); !ok || cur != "" {
			return fmt.Errorf("%w: another client may have it open", errBusy)
		}
		return nil
	}
	if last == nil || last.Status != "inProgress" || last.ID == "" {
		return fmt.Errorf("%w: another client may have it open", errBusy)
	}
	if !a.ownsTurn(s.ID, thread, last.ID) && !last.ownedBy(s.ID) {
		return fmt.Errorf("%w: another client may have it open", errBusy)
	}
	if last.ID != turn {
		if !r.replaceActiveIf(thread, turn, last.ID) {
			return fmt.Errorf("%w: another client may have it open", errBusy)
		}
	}
	return settleTurn(ctx, r, thread, last.ID)
}

// settleTurn ends the verified turn thread is still running before another
// starts, since app-server would add the new prompt to that turn. It binds
// turn/interrupt strictly to verified and fails closed with errBusy if a
// different, unverified turn becomes active on thread.
func settleTurn(ctx context.Context, r *rpc, thread, verified string) error {
	cur, _ := r.activeTurn(thread)
	if cur == "" {
		return nil
	}
	if cur != verified {
		return fmt.Errorf("%w: another client may have it open", errBusy)
	}
	interrupt(r, thread, verified)
	deadline := time.After(interruptGrace)
	poll := time.NewTicker(pollInterval)
	defer poll.Stop()
	for {
		cur, changed := r.activeTurn(thread)
		if cur == "" {
			return nil
		}
		if cur != verified {
			return fmt.Errorf("%w: another client may have it open", errBusy)
		}
		select {
		case <-changed:
		case <-poll.C:
			if idle, err := isIdle(ctx, r, thread); err == nil && idle {
				r.clearActive(thread, verified)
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
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), interruptGrace)
		defer cancel()
		_ = r.call(ctx, "turn/interrupt", map[string]any{"threadId": thread, "turnId": turn}, nil)
	}()
}

func isIdle(ctx context.Context, r *rpc, thread string) (bool, error) {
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
		return false, err
	}
	if read.Thread.ID == "" || read.Thread.ID != thread {
		return false, fmt.Errorf("codex: thread/read returned thread %q for %q", read.Thread.ID, thread)
	}
	return isInactiveStatus(read.Thread.Status.Type), nil
}
