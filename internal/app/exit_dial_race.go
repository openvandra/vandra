package app

import (
	"context"
	"errors"
	"fmt"
	"time"

	keywire "github.com/openvandra/keywire/go"
)

var errExitDiscovery = errors.New("exit locality discovery failed")

type exitDialAttempt func(context.Context) (*keywire.Conn, error)

func raceExit(ctx context.Context, endpoints, relays []exitDialAttempt) (*keywire.Conn, error) {
	if len(endpoints)+len(relays) == 0 {
		return nil, errors.New("exit has no endpoints")
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	type result struct {
		conn *keywire.Conn
		err  error
	}
	results := make(chan result)
	type queuedAttempt struct {
		dial    exitDialAttempt
		timeout time.Duration
	}
	queue := func(attempts []exitDialAttempt, timeout time.Duration) chan queuedAttempt {
		pending := make(chan queuedAttempt, len(attempts))
		for _, attempt := range attempts {
			pending <- queuedAttempt{attempt, timeout}
		}
		close(pending)
		return pending
	}
	directQueue, relayQueue := queue(endpoints, 5*time.Second), queue(relays, 10*time.Second)
	run := func(attempt queuedAttempt) bool {
		if ctx.Err() != nil {
			return false
		}
		attemptCtx, stop := context.WithTimeout(ctx, attempt.timeout)
		c, err := attempt.dial(attemptCtx)
		stop()
		select {
		case results <- result{c, err}:
			return err != nil && !errors.Is(err, keywire.ErrShareEnded)
		case <-ctx.Done():
			if c != nil {
				_ = c.Close()
			}
			return false
		}
	}
	start := func(own, other chan queuedAttempt, workers int) {
		for range workers {
			go func() {
				for attempt := range own {
					if !run(attempt) {
						return
					}
				}
				for attempt := range other {
					if !run(attempt) {
						return
					}
				}
			}()
		}
	}
	// Each kind starts independently; idle workers help the remaining queue.
	directSlots := min(2, len(endpoints))
	relaySlots := min(4-directSlots, len(relays))
	directSlots = min(4-relaySlots, len(endpoints))
	start(directQueue, relayQueue, directSlots)
	start(relayQueue, directQueue, relaySlots)
	var last error
	for range len(endpoints) + len(relays) {
		select {
		case <-ctx.Done():
			if errors.Is(ctx.Err(), context.DeadlineExceeded) && last != nil {
				return nil, fmt.Errorf("exit dial timed out: %w", last)
			}
			return nil, ctx.Err()
		case r := <-results:
			if r.err == nil || errors.Is(r.err, keywire.ErrShareEnded) {
				return r.conn, r.err
			}
			if last == nil || errors.Is(last, errExitDiscovery) || !errors.Is(r.err, errExitDiscovery) && !errors.Is(r.err, context.Canceled) && !errors.Is(r.err, context.DeadlineExceeded) {
				last = r.err
			}
		}
	}
	return nil, last
}
