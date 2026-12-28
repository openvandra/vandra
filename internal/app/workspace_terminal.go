package app

import (
	"cmp"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/agentprocess"
	"github.com/openvandra/vandra/internal/apppb"
)

const terminalHistory = 64 << 10
const maxTerminals = 16

type terminals struct {
	mu      sync.Mutex
	shells  map[terminalKey]*shell
	changed chan struct{}
	closed  bool
	viewers atomic.Int32
}

type terminalKey struct{ session, id string }

type shell struct {
	id      string
	number  uint32
	pty     *agentprocess.PTY
	stream  io.ReadWriteCloser
	name    string
	stop    func()
	input   chan []byte
	done    chan struct{}
	mu      sync.Mutex
	history [terminalHistory]byte
	modes   terminalModes
	redrawn bool
	written int64
	changed chan struct{}
	ended   bool
}

func (ts *terminals) open(key terminalKey, dir, name string) (*shell, error) {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	if ts.closed {
		return nil, errors.New("terminal service stopped")
	}
	if s := ts.shells[key]; s != nil || name == "" {
		return s, nil
	}
	if len(ts.shells) >= maxTerminals {
		return nil, &state.Rejection{Code: "busy", Message: "too many open terminals"}
	}
	if !filepath.IsAbs(dir) {
		return nil, invalid("the session has no working directory")
	}
	env := append(os.Environ(), "TERM=xterm-256color")
	if runtime.GOOS != "windows" {
		env = append(env, "SHELL="+name)
	}
	p, err := agentprocess.StartPTY(name, nil, dir, env)
	if err != nil {
		return nil, err
	}
	var used [maxTerminals + 1]bool
	for k, s := range ts.shells {
		if k.session == key.session {
			used[s.number] = true
		}
	}
	number := slices.Index(used[1:], false) + 1
	s := &shell{
		id: key.id, number: uint32(number), name: filepath.Base(name),
		pty: p, stream: p.Stream, stop: p.Kill,
		input: make(chan []byte, 8), done: make(chan struct{}), changed: make(chan struct{}),
	}
	if ts.shells == nil {
		ts.shells = make(map[terminalKey]*shell)
	}
	ts.shells[key] = s
	ts.notify()
	drained := make(chan struct{})
	go func() {
		defer close(drained)
		s.read()
	}()
	stopInput := make(chan struct{})
	written := make(chan struct{})
	go func() { defer close(written); s.write(stopInput) }()
	go func() {
		_ = p.Wait(drained)
		close(stopInput)
		<-written
		ts.mu.Lock()
		delete(ts.shells, key)
		ts.notify()
		s.mu.Lock()
		s.ended = true
		close(s.done)
		close(s.changed)
		s.mu.Unlock()
		ts.mu.Unlock()
	}()
	return s, nil
}

// Call with ts.mu held. Viewers also wake when another terminal starts or exits.
func (ts *terminals) notify() {
	if ts.changed != nil {
		close(ts.changed)
	}
	ts.changed = make(chan struct{})
}

func (ts *terminals) list(session string) (*apppb.WorkspaceShellList, <-chan struct{}) {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	if ts.changed == nil {
		ts.changed = make(chan struct{})
	}
	var list []*apppb.WorkspaceShell
	for k, s := range ts.shells {
		if k.session == session {
			list = append(list, &apppb.WorkspaceShell{Id: k.id, Number: s.number})
		}
	}
	slices.SortFunc(list, func(a, b *apppb.WorkspaceShell) int { return cmp.Compare(a.Number, b.Number) })
	return &apppb.WorkspaceShellList{Items: list}, ts.changed
}

func (ts *terminals) count() int {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	return len(ts.shells)
}

func (ts *terminals) stop(id string) {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	for k, s := range ts.shells {
		if k.session == id {
			s.stop()
		}
	}
}

func (ts *terminals) shutdown() {
	ts.mu.Lock()
	ts.closed = true
	stopped := make([]<-chan struct{}, 0, len(ts.shells))
	for _, s := range ts.shells {
		stopped = append(stopped, s.done)
		s.stop()
	}
	ts.mu.Unlock()
	for _, done := range stopped {
		<-done
	}
}

func (s *shell) write(stop <-chan struct{}) {
	for {
		select {
		case <-stop:
			return
		case b := <-s.input:
			s.mu.Lock()
			s.redrawn = false
			s.mu.Unlock()
			if _, err := s.stream.Write(b); err != nil {
				return
			}
		}
	}
}

func (s *shell) read() {
	s.modes.init()
	buf := make([]byte, 8192)
	for {
		n, err := s.stream.Read(buf)
		if n > 0 {
			s.mu.Lock()
			s.modes.track(buf[:n], s.written)
			pos := int(s.written % terminalHistory)
			copied := copy(s.history[pos:], buf[:n])
			copy(s.history[:], buf[copied:n])
			s.written += int64(n)
			close(s.changed)
			s.changed = make(chan struct{})
			s.mu.Unlock()
		}
		if err != nil {
			return
		}
	}
}

func (s *shell) screen(at int64) (*apppb.TerminalScreen, int64, <-chan struct{}) {
	s.mu.Lock()
	defer s.mu.Unlock()
	first := max(0, s.written-terminalHistory)
	reset := at < first
	var prefix string
	if reset && first > 0 && !s.ended {
		var redraw bool
		prefix, redraw = s.modes.restore(first)
		// The retained output can contain only incremental edits. Ask the
		// editor to redraw without sending any input. Until new input or a
		// new attachment, a large repaint cannot itself trigger another.
		if redraw && (at < 0 || !s.redrawn) {
			s.pty.Redraw()
			s.redrawn = true
		}
	}
	at = max(at, first)
	n := int(s.written - at)
	pos := int(at % terminalHistory)
	head := min(n, terminalHistory-pos)
	data := make([]byte, 0, len(prefix)+n)
	data = append(data, prefix...)
	data = append(data, s.history[pos:pos+head]...)
	data = append(data, s.history[:n-head]...)
	return &apppb.TerminalScreen{Data: data, Running: !s.ended, Restart: reset, Shell: s.name}, s.written, s.changed
}
