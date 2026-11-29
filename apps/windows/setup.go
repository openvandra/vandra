//go:build windows

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
)

// setup is the first launch's choice, made before the Node first starts:
// start a new Network here, or join one. It runs the bundled vandra to
// look for Nodes and to join. Its callbacks come on other goroutines.
type setup struct {
	binary, dir string
	// force joins over a Network the folder is already in, dropping it.
	force bool
	// onReady is called once the Node may start: on a new Network, named,
	// or on the one joined ("").
	onReady func(network string)

	mu      sync.Mutex
	joining *exec.Cmd
	code    func(string, error)
	waiter  func(error)
	done    bool
	outcome error
}

// joinRoute is the first launch's route that joins by link at once, as the
// page asks once the person chose to have this machine join.
func joinRoute(link string) string { return "#/join/" + escapeUnreserved(link) }

// setupNeeded says whether the Node has yet to be set up in dir.
func setupNeeded(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, "identity.json"))
	return errors.Is(err, os.ErrNotExist)
}

// discover gives the Nodes found on the local network, as vandra's JSON.
func (s *setup) discover(done func(any, error)) {
	go func() {
		out, _, err := runQuiet(s.binary, "discover", "--json")
		if err != nil {
			done(nil, errors.New("looking failed"))
			return
		}
		var found any
		if err := json.Unmarshal(out, &found); err != nil {
			done(nil, errors.New("looking failed"))
			return
		}
		done(found, nil)
	}()
}

// start sets up a new Network: the Node makes one when it first runs.
func (s *setup) start(name string) {
	s.cancel()
	s.onReady(name)
}

// join asks the Node at link to let this one in, telling code the code to
// show once known, or why it failed before.
func (s *setup) join(link string, code func(string, error)) {
	s.cancel()
	args := []string{"join", "--dir", s.dir}
	if s.force {
		args = append(args, "--force")
	}
	cmd := hidden(exec.Command(s.binary, append(args, link)...))
	out, err := cmd.StdoutPipe()
	if err != nil {
		code("", err)
		return
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	s.mu.Lock()
	s.done, s.outcome, s.code = false, nil, code
	s.mu.Unlock()
	if err := cmd.Start(); err != nil {
		s.finish(nil, err)
		return
	}
	s.mu.Lock()
	s.joining = cmd
	s.mu.Unlock()
	go func() {
		var said []byte
		buf := make([]byte, 512)
		for {
			n, err := out.Read(buf)
			said = append(said, buf[:n]...)
			if c, ok := codeIn(string(said)); ok {
				s.mu.Lock()
				code := s.code
				s.code = nil
				s.mu.Unlock()
				if code != nil {
					code(c, nil)
				}
			}
			if err != nil || len(said) > 64<<10 {
				_, _ = io.Copy(io.Discard, out)
				break
			}
		}
		err := cmd.Wait()
		if err != nil {
			err = errors.New(joinReason(stderr.String()))
		}
		s.finish(cmd, err)
	}()
}

// wait tells done once the join ends; once it succeeds, the Node starts.
func (s *setup) wait(done func(error)) {
	s.mu.Lock()
	if s.done {
		outcome := s.outcome
		s.mu.Unlock()
		done(outcome)
		return
	}
	s.waiter = done
	s.mu.Unlock()
}

func (s *setup) cancel() {
	s.mu.Lock()
	cmd := s.joining
	s.joining = nil
	s.mu.Unlock()
	if cmd == nil {
		return
	}
	_ = cmd.Process.Kill()
	s.finish(nil, errors.New("cancelled"))
}

// finish ends the join cmd ran, or the one going on when cmd is nil.
func (s *setup) finish(cmd *exec.Cmd, err error) {
	s.mu.Lock()
	if cmd != nil && s.joining != cmd {
		s.mu.Unlock()
		return
	}
	s.joining = nil
	code, waiter := s.code, s.waiter
	s.code, s.waiter = nil, nil
	s.done, s.outcome = true, err
	s.mu.Unlock()
	if err != nil && code != nil {
		code("", err)
	}
	if waiter != nil {
		waiter(err)
	}
	if err == nil {
		s.onReady("")
	}
}
