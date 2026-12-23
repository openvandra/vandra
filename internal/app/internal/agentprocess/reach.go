package agentprocess

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"time"
)

// On Windows, connecting to a holder's socket, asking who serves it and
// hanging up can each stand still for good, whatever the context or the
// connection's deadlines say. They are done on the side, and given up on
// at the limit: a session must be free to be stopped again.

// The steps, and how long hanging up is waited for; variables for tests.
var (
	dialSocket = func(ctx context.Context, socket string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "unix", socket)
	}
	askPeer    = peerPid
	hangUp     = net.Conn.Close
	hangUpWait = 2 * time.Second
)

// maxAside bounds what is done on the side, what was given up on and has
// not come back among it: past that nothing more is begun.
const maxAside = 64

var asides = make(chan struct{}, maxAside)

// aside gives what do does, or ctx's error once that ends. What do gives
// too late is left to late.
func aside[T any](ctx context.Context, do func() (T, error), late func(T)) (T, error) {
	var none T
	select {
	case asides <- struct{}{}:
	case <-ctx.Done():
		return none, ctx.Err()
	}
	type result struct {
		value T
		err   error
	}
	// Unbuffered, so that a result has one owner.
	given := make(chan result)
	go func() {
		defer func() { <-asides }()
		value, err := do()
		select {
		case given <- result{value, err}:
		case <-ctx.Done():
			if err == nil {
				late(value)
			}
		}
	}()
	select {
	case r := <-given:
		return r.value, r.err
	case <-ctx.Done():
		return none, ctx.Err()
	}
}

// within does do, waiting for it no longer than limit.
func within(limit time.Duration, do func()) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		do()
	}()
	select {
	case <-done:
	case <-time.After(limit):
	}
}

// letGo hangs up c.
func letGo(c net.Conn) {
	hangUp := hangUp
	within(hangUpWait, func() { _ = hangUp(c) })
}

// reach connects to socket and has with do the connection and who serves
// it, hanging up if do fails; late has what do gives too late. It gives
// ErrNotHeld where nothing serves socket, whose file is then removed.
func reach[T any](ctx context.Context, socket string, do func(net.Conn, identity) (T, error), late func(T)) (T, error) {
	dialSocket, askPeer, hangUp := dialSocket, askPeer, hangUp
	got, err := aside(ctx, func() (T, error) {
		var none T
		c, err := dialSocket(ctx, socket)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) || refused(err) {
				return none, ErrNotHeld
			}
			return none, fmt.Errorf("hold: %w", err)
		}
		got, err := do(c, identify(askPeer(c)))
		if err != nil {
			_ = hangUp(c)
		}
		return got, err
	}, late)
	switch {
	case errors.Is(err, ErrNotHeld):
		// Here, not on the side: late, it could be another's by now.
		_ = os.Remove(socket)
	case err != nil && errors.Is(err, ctx.Err()):
		err = fmt.Errorf("hold: the holder was not reached in time: %w", err)
	}
	return got, err
}
