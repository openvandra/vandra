package codex

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sync"

	"github.com/Bowl42/vandra/internal/app/internal/hidden"
	"github.com/Bowl42/vandra/internal/app/internal/tail"
)

// Engine threads are ephemeral and need raw events and per-thread tool
// settings. Their process must end with the Node, unlike daemon turns;
// keeping it separate leaves the user's sessions' connection and routing alone.
type engineProcess struct {
	*rpc
	models []nativeModel
}

// engineProcess returns the running engine process, starting one if
// needed. Its own lock keeps a slow start from holding up the adapter.
func (a *Agent) engineProcess(ctx context.Context) (*engineProcess, error) {
	a.engineMu.Lock()
	defer a.engineMu.Unlock()
	if a.engine != nil {
		if a.engine.alive() {
			return a.engine, nil
		}
		a.engine.close()
		a.engine = nil
	}
	w, err := a.startServerProcess()
	if err != nil {
		return nil, err
	}
	p := &engineProcess{rpc: newRPC(w)}
	if err := handshake(ctx, p.rpc); err != nil {
		p.close()
		return nil, err
	}
	p.models, err = a.listModels(ctx, p.rpc)
	if err != nil {
		p.close()
		return nil, err
	}
	a.mu.Lock()
	closing := a.closing
	a.mu.Unlock()
	if closing {
		p.close()
		return nil, errors.New("codex: agent closing")
	}
	a.engine = p
	return p, nil
}

// stdioWire owns the pipes and child so closing RPC also kills and reaps it.
type stdioWire struct {
	cmd    *exec.Cmd
	in     *os.File
	out    *os.File
	lines  *bufio.Scanner
	stderr *tail.Buffer
	done   chan struct{}
	once   sync.Once
}

func (a *Agent) startServerProcess() (*stdioWire, error) {
	childStdin, parentIn, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	parentOut, childOut, err := os.Pipe()
	if err != nil {
		_ = parentIn.Close()
		_ = childStdin.Close()
		return nil, err
	}
	cmd := hidden.Command(a.Command, "app-server")
	// Each thread has a directory of its own; the process, one that lasts.
	cmd.Env, cmd.Dir = a.env(), os.TempDir()
	stderr := tail.New(maxDaemonOutput)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = childStdin, childOut, stderr
	err = cmd.Start()
	_ = childStdin.Close()
	_ = childOut.Close()
	if err != nil {
		_ = parentIn.Close()
		_ = parentOut.Close()
		return nil, err
	}
	w := &stdioWire{cmd: cmd, in: parentIn, out: parentOut, stderr: stderr, done: make(chan struct{})}
	w.lines = bufio.NewScanner(parentOut)
	w.lines.Buffer(nil, maxFrame+2)
	go func() {
		_ = cmd.Wait()
		close(w.done)
	}()
	return w, nil
}

func (w *stdioWire) read(context.Context) ([]byte, error) {
	if w.lines.Scan() {
		if b := w.lines.Bytes(); len(b) <= maxFrame {
			return b, nil
		}
	}
	err := w.lines.Err()
	if err == nil {
		err = errors.New("app-server stdout ended or exceeded the frame limit")
	}
	_ = w.close()
	return nil, fmt.Errorf("%w: %s", err, truncate(w.stderr.LastLine(), 4096))
}

func (w *stdioWire) write(ctx context.Context, msg []byte) error {
	if len(msg) > maxFrame {
		return errors.New("codex: app-server frame exceeds limit")
	}
	// Windows' anonymous pipes take no deadline; ctx ending closes the
	// process, which ends the write, on every system.
	if deadline, ok := ctx.Deadline(); ok {
		if err := w.in.SetWriteDeadline(deadline); err != nil && !errors.Is(err, os.ErrNoDeadline) {
			return err
		}
	}
	stop := context.AfterFunc(ctx, func() { _ = w.close() })
	defer stop()
	_, err := w.in.Write(append(msg, '\n'))
	return err
}

func (w *stdioWire) close() error {
	w.once.Do(func() {
		_ = w.cmd.Process.Kill()
		_ = w.in.Close()
		_ = w.out.Close()
		<-w.done
	})
	return nil
}
