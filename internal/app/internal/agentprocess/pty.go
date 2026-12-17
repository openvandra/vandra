package agentprocess

import (
	"io"
	"sync"

	pty "github.com/aymanbagabas/go-pty"
)

// PTY owns the terminal process, including jobs in separate process groups.
type PTY struct {
	sizeMu   sync.Mutex
	terminal pty.Pty
	Stream   io.ReadWriteCloser
	cmd      *pty.Cmd
	Kill     func()
	cleanup  func()
}

func StartPTY(name string, args []string, dir string, env []string) (*PTY, error) {
	p, err := pty.New()
	if err != nil {
		return nil, err
	}
	stream, err := terminalIO(p)
	if err != nil {
		_ = p.Close()
		return nil, err
	}
	cmd := p.Command(name, args...)
	cmd.Dir, cmd.Env = dir, env
	var kill, cleanup func()
	if err = p.Resize(80, 24); err == nil {
		kill, cleanup, err = startTerminal(cmd)
	}
	if err != nil {
		if stream != p {
			_ = stream.Close()
		}
		_ = p.Close()
		return nil, err
	}
	return &PTY{terminal: p, Stream: stream, cmd: cmd, Kill: kill, cleanup: cleanup}, nil
}

func (p *PTY) Resize(cols, rows int) error {
	p.sizeMu.Lock()
	defer p.sizeMu.Unlock()
	return p.terminal.Resize(cols, rows)
}

// Wait reaps the leader before draining output. Remaining jobs may hold the slave open.
func (p *PTY) Wait(drained <-chan struct{}) error {
	err := p.cmd.Wait()
	p.cleanup()
	drainTerminal(p.terminal, p.Stream, drained)
	return err
}
