package codex

import (
	"context"

	"errors"
	"time"
)

// errBusy reports a thread still running a turn that would not end.
var errBusy = errors.New("codex: the thread is still running an earlier turn")

// pollInterval spaces checks of a thread's status while waiting for its
// turn to end, in case the notification saying so was missed.
const pollInterval = time.Second

// findActive records the turn thread is running, as app-server lists it.
func findActive(ctx context.Context, r *rpc, thread string) error {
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
		return err
	}
	if len(page.Data) == 1 && page.Data[0].Status == "inProgress" {
		r.setActive(thread, page.Data[0].ID)
	}
	return nil
}

// settle ends a turn thread is still running before another starts, since
// app-server would add the new prompt to that turn. Such a turn is one the
// session has already recorded as ended, its connection having gone or
// its Turn having returned early.
func settle(ctx context.Context, r *rpc, thread string) error {
	turn, _ := r.activeTurn(thread)
	if turn == "" {
		return nil
	}
	interrupt(r, thread, turn)
	deadline := time.After(interruptGrace)
	poll := time.NewTicker(pollInterval)
	defer poll.Stop()
	for {
		turn, changed := r.activeTurn(thread)
		if turn == "" {
			return nil
		}
		select {
		case <-changed:
		case <-poll.C:
			if idle, err := isIdle(ctx, r, thread); err == nil && idle {
				r.clearActive(thread, turn)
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
	return read.Thread.Status.Type != "active", nil
}
