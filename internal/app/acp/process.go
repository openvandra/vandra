package acp

import (
	"io"
	"os"
	"os/exec"
	"sync"
	"sync/atomic"
	"time"

	"github.com/openvandra/vandra/internal/app/internal/agentprocess"
)

const (
	// stopWait is how long an agent has to end once its input closes,
	// and again once told to terminate, before it is killed.
	stopWait = 3 * time.Second
	// keptLog bounds what is kept of the agent's standard error.
	keptLog = 8 << 10
)

// Command is an agent's program to run: run directly, never through a
// shell. Env, if set, is its whole environment.
type Command struct {
	Path string
	Args []string
	Dir  string
	Env  []string
}

// Process is an agent's program running, spoken to over a Conn.
type Process struct {
	*Conn
	cmd       *exec.Cmd
	tree      *agentprocess.Tree
	stdin     io.Closer
	held      *agentprocess.Held
	detachErr error
	detached  atomic.Bool
	closeHeld func()
	exited    chan struct{}
	exit      error
	log       *tail
	once      sync.Once
}

// Start runs the agent's program and speaks to it, h told what it sends
// unasked. The program and what it starts end with Close.
func Start(c Command, h Handler) (*Process, error) {
	cmd, err := agentprocess.Command(c.Path, c.Args...)
	if err != nil {
		return nil, err
	}
	cmd.Dir, cmd.Env = c.Dir, c.Env
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	// A pipe of its own rather than StdoutPipe, which Wait closes: the
	// last messages are read even once the program has ended.
	stdout, w, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	cmd.Stdout = w
	log := &tail{}
	cmd.Stderr = log
	tree, err := agentprocess.Start(cmd)
	_ = w.Close()
	if err != nil {
		_ = stdout.Close()
		return nil, err
	}
	p := &Process{cmd: cmd, tree: tree, stdin: stdin, exited: make(chan struct{}), log: log}
	p.Conn = NewConn(stdout, stdin, h)
	// A program no longer spoken to is ended, which also ends a write
	// to it that closing its input does not.
	go func() {
		<-p.Done()
		p.Close()
	}()
	go func() {
		err := cmd.Wait()
		if err == nil {
			err = ErrClosed
		}
		p.exit = &ExitError{Err: err, Log: log.String()}
		close(p.exited)
		// What it wrote before it ended is read first.
		select {
		case <-p.Done():
		case <-time.After(stopWait):
		}
		p.Conn.Close(p.exit)
		_ = stdout.Close()
	}()
	return p, nil
}

// ExitError is the agent's program having ended, with the end of what it
// wrote to standard error.
type ExitError struct {
	Err error
	Log string
}

func (e *ExitError) Error() string {
	if e.Log == "" {
		return "acp: agent exited: " + e.Err.Error()
	}
	return "acp: agent exited: " + e.Err.Error() + ": " + e.Log
}

func (e *ExitError) Unwrap() error { return e.Err }

// Exited is closed once the program has ended.
func (p *Process) Exited() <-chan struct{} { return p.exited }

// Err says why the connection ended: once the program has, how it ended
// and the end of its standard error.
func (p *Process) Err() error {
	select {
	case <-p.exited:
		return p.exit
	default:
		return p.Conn.Err()
	}
}

// Log is the end of what the program wrote to standard error.
func (p *Process) Log() string { return p.log.String() }

// Held is the process holder backing p, or nil when p was started directly.
func (p *Process) Held() *agentprocess.Held { return p.held }

// Detach lets go of a held process without ending the agent, for another
// process to attach to it. On a direct process it closes p.
func (p *Process) Detach() {
	if p.held == nil {
		p.Close()
		return
	}
	p.once.Do(func() {
		p.detached.Store(true)
		p.Conn.Detach(p.detachErr)
		p.held.Release()
	})
}

// Close ends the program: it closes its input, then terminates it and
// what it started, then kills them, waiting a little between each.
func (p *Process) Close() {
	if p.closeHeld != nil {
		p.once.Do(p.closeHeld)
		return
	}
	p.once.Do(func() {
		p.Conn.Close(ErrClosed)
		_ = p.stdin.Close()
		for _, next := range []func(){p.tree.Terminate, p.tree.Kill} {
			select {
			case <-p.exited:
				p.tree.Kill()
				return
			case <-time.After(stopWait):
			}
			next()
		}
		<-p.exited
	})
}

// tail keeps the last keptLog bytes written to it.
type tail struct {
	mu  sync.Mutex
	buf []byte
}

func (t *tail) Write(b []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, b...)
	if over := len(t.buf) - keptLog; over > 0 {
		t.buf = append(t.buf[:0], t.buf[over:]...)
	}
	return len(b), nil
}

func (t *tail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.buf)
}
