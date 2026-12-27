package agentprocess

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"sync"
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

// maxAside bounds what is done on the side for one socket, what was given up
// on and has not come back among it: past that nothing more is begun for
// it. Each socket has its own, so that one that stands still costs no other.
const maxAside = 3

// asides are what is done on the side, by socket: all of it, and what of it
// was given up on. A socket with none has no entry.
var (
	asidesMu sync.Mutex
	asides   = map[string]*asideCount{}
)

type asideCount struct{ all, stuck int }

// asideStep is one of them, guarded by asidesMu.
type asideStep struct {
	socket        string
	back, givenUp bool
}

func beginAside(socket string) (*asideStep, error) {
	asidesMu.Lock()
	defer asidesMu.Unlock()
	n := asides[socket]
	if n == nil {
		n = &asideCount{}
		asides[socket] = n
	}
	if n.all >= maxAside {
		return nil, fmt.Errorf("hold: %d earlier tries to reach the holder have not come back", n.all)
	}
	n.all++
	return &asideStep{socket: socket}, nil
}

func (s *asideStep) comeBack() {
	asidesMu.Lock()
	defer asidesMu.Unlock()
	s.back = true
	n := asides[s.socket]
	if n.all--; s.givenUp {
		n.stuck--
	}
	if n.all == 0 {
		delete(asides, s.socket)
	}
}

func (s *asideStep) giveUp() {
	asidesMu.Lock()
	defer asidesMu.Unlock()
	if !s.back {
		s.givenUp = true
		asides[s.socket].stuck++
	}
}

// Stuck says whether something done to reach the holder on socket was given
// up on and has not come back. What is tried again by itself waits for it,
// to leave the tries there are to the user.
func Stuck(socket string) bool {
	asidesMu.Lock()
	defer asidesMu.Unlock()
	n := asides[socket]
	return n != nil && n.stuck > 0
}

// aside gives what do does for socket, or ctx's error once that ends. What
// do gives too late is left to late.
func aside[T any](ctx context.Context, socket string, do func() (T, error), late func(T)) (T, error) {
	var none T
	step, err := beginAside(socket)
	if err != nil {
		return none, err
	}
	type result struct {
		value T
		err   error
	}
	// Unbuffered, so that a result has one owner.
	given := make(chan result)
	go func() {
		value, err := do()
		step.comeBack()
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
		step.giveUp()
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
	// Not waited for: it may stand still too, and the step with it.
	drop := func(c net.Conn) { go func() { _ = hangUp(c) }() }
	got, err := aside(ctx, socket, func() (T, error) {
		var none T
		c, err := dialSocket(ctx, socket)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) || refused(err) {
				return none, ErrNotHeld
			}
			return none, fmt.Errorf("hold: %w", err)
		}
		if err := ctx.Err(); err != nil {
			// The holder takes the latest to connect for its Node: this one
			// is not to keep it from who has it by now.
			drop(c)
			return none, err
		}
		got, err := do(c, identify(askPeer(c)))
		if err != nil {
			drop(c)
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

// reachInspect dials a holder's companion read-only inspect socket. Unlike
// reach, os.ErrNotExist is NOT treated as ErrNotHeld because an older holder
// may still be serving the main socket without an inspect endpoint.
func reachInspect[T any](ctx context.Context, qsock string, do func(net.Conn) (T, error)) (T, error) {
	dialSocket, hangUp := dialSocket, hangUp
	drop := func(c net.Conn) { go func() { _ = hangUp(c) }() }
	got, err := aside(ctx, qsock, func() (T, error) {
		var none T
		c, err := dialSocket(ctx, qsock)
		if err != nil {
			if refused(err) {
				return none, ErrNotHeld
			}
			if errors.Is(err, os.ErrNotExist) {
				return none, errors.New("hold: holder does not support read-only inspect")
			}
			return none, fmt.Errorf("hold: %w", err)
		}
		defer drop(c)
		if err := ctx.Err(); err != nil {
			return none, err
		}
		return do(c)
	}, func(T) {})
	if err != nil && errors.Is(err, ctx.Err()) {
		err = fmt.Errorf("hold: the holder was not reached in time: %w", err)
	}
	return got, err
}
