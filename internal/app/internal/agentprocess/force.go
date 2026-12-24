package agentprocess

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"time"
)

// forceWait bounds waiting for what is ended by its process id to go; a
// variable for tests.
var forceWait = 3 * time.Second

// errGone says no process has the id asked about.
var errGone = errors.New("no such process")

// identity is one process: an id is given to another once its process has
// ended, which when it started tells apart. started is in the system's own
// unit, zero where it could not be read.
type identity struct {
	pid     int
	started uint64
}

func identify(pid int) identity {
	if pid <= 0 {
		return identity{}
	}
	started, _, err := startOf(pid)
	if err != nil {
		return identity{pid: pid}
	}
	return identity{pid: pid, started: started}
}

// running says whether i still runs; one that has ended and is not yet
// reaped does not.
func (i identity) running() bool {
	started, ended, err := startOf(i.pid)
	return err == nil && !ended && started == i.started
}

// confirm refuses to take the process now with i's id for i unless it
// started when i did.
func (i identity) confirm() error {
	if i.pid <= 0 {
		return errors.New("hold: its process id is not known")
	}
	started, _, err := startOf(i.pid)
	switch {
	case err != nil:
		return fmt.Errorf("hold: process %d was not ended: %w", i.pid, err)
	case i.started == 0 || started != i.started:
		return fmt.Errorf("hold: process %d was not ended: it cannot be told to be the same one", i.pid)
	}
	return nil
}

// KillAgent stops the agent by its process id, with what it started, for
// when its holder does not; one already gone is left at that. It ends
// nothing it cannot tell to be the agent.
func (h *Held) KillAgent() error { return killOnce(h.agent, true) }

func killOnce(i identity, group bool) error {
	if _, _, err := startOf(i.pid); i.pid > 0 && errors.Is(err, errGone) {
		return nil
	}
	return i.kill(group)
}

// Force ends the agent by its process id, and its holder too should it not
// notice: one that is wedged would keep the socket, and with it the session,
// from being used again. An error says what may still run; it can be tried
// again then.
func (h *Held) Force() error {
	err := h.KillAgent()
	if err != nil && !holderTakesAgent {
		return err
	}
	ended := []identity{h.agent}
	select {
	case <-h.done:
	case <-time.After(forceWait):
		// A holder within this process goes with it.
		if h.holder.pid != os.Getpid() {
			err = errors.Join(err, killOnce(h.holder, false))
			ended = append(ended, h.holder)
		}
	}
	letGo(h.conn)
	if err != nil {
		return err
	}
	return allGo(ended)
}

func allGo(all []identity) error {
	for _, i := range all {
		if !goes(i) {
			return fmt.Errorf("hold: process %d is still running", i.pid)
		}
	}
	return nil
}

func goes(i identity) bool {
	for end := time.Now().Add(forceWait); i.running(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			return false
		}
	}
	return true
}

// Server is the holder serving on a socket, known from the system rather
// than from what it says, for one that says nothing.
type Server struct{ id identity }

func (s Server) Pid() int      { return s.id.pid }
func (s Server) Running() bool { return s.id.running() }

// ServerOf finds the holder serving on socket, ErrNotHeld without one.
func ServerOf(ctx context.Context, socket string) (Server, error) {
	type server struct {
		conn net.Conn
		Server
	}
	s, err := reach(ctx, socket, func(c net.Conn, holder identity) (server, error) {
		if holder.pid == os.Getpid() {
			return server{}, errors.New("hold: the holder is this process")
		}
		return server{c, Server{holder}}, holder.confirm()
	}, func(s server) { letGo(s.conn) })
	if err != nil {
		return Server{}, err
	}
	letGo(s.conn)
	return s.Server, nil
}

// ForceSocket ends the holder serving on socket, and the agent it runs, for
// one that takes connections and says nothing. An error says what may
// still run; it can be tried again then.
func ForceSocket(ctx context.Context, socket string) error {
	asking, cancel := context.WithTimeout(ctx, forceWait)
	defer cancel()
	server, err := ServerOf(asking, socket)
	if errors.Is(err, ErrNotHeld) {
		return nil
	}
	if err != nil {
		return err
	}
	holder := server.id
	// Listing is given a time of its own: a busy machine is slow at both.
	listing, cancel := context.WithTimeout(ctx, forceWait)
	defer cancel()
	agents, err := aside(listing, socket, func() ([]identity, error) { return agentsOf(listing, holder) }, func([]identity) {})
	for _, agent := range agents {
		err = errors.Join(err, killOnce(agent, true))
	}
	if err != nil && !holderTakesAgent {
		return fmt.Errorf("hold: holder %d is left, as its agent may still run: %w", holder.pid, err)
	}
	err = errors.Join(err, killOnce(holder, false))
	if err == nil {
		err = allGo(append(agents, holder))
	}
	if err == nil {
		_ = os.Remove(socket)
	}
	return err
}
