package admission

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"
)

const restartDelay = 3 * time.Second
const maxRestartDelay = 30 * time.Second

// ErrBusy denies a concurrent call without stopping the current process.
var ErrBusy = errors.New("admission: busy")
var errBackoff = errors.New("admission: waiting to restart")

// Plugin supervises an explicitly enabled process. Restarts happen on demand,
// with exponential backoff; callers never queue behind another operation.
type Plugin struct {
	mu      sync.Mutex
	ctx     context.Context
	id      string
	argv    []string
	env     []string
	dir     string
	process *process
	retry   time.Time
	delay   time.Duration
	now     func() time.Time
	closed  atomic.Bool
	enabled atomic.Bool
	http    atomic.Bool
}

func Start(ctx context.Context, id string, argv []string, dir string) (*Plugin, error) {
	env := pluginEnvironment(id)
	child, err := startProcess(ctx, id, argv, dir, env)
	if err != nil {
		return nil, err
	}
	p := &Plugin{ctx: ctx, id: id, argv: append([]string(nil), argv...), env: env, dir: dir, process: child, delay: restartDelay, now: time.Now}
	p.http.Store(len(child.identity.Capabilities) == 2)
	if id == "password" {
		on, err := child.PasswordStatus(ctx)
		if err != nil {
			child.Close()
			return nil, err
		}
		p.enabled.Store(on)
	}
	return p, nil
}

func (p *Plugin) ID() string { return p.id }

// Enabled reports the last password status without I/O or starting a process.
// The value survives backoff and is refreshed at start, restart and change.
func (p *Plugin) Enabled() bool { return p.enabled.Load() }
func (p *Plugin) Close() {
	p.closed.Store(true)
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.process != nil {
		p.process.Close()
	}
}

func (p *Plugin) failed() {
	if p.process != nil {
		p.process.Close()
		p.process = nil
	}
	p.retry = p.now().Add(p.delay)
	p.delay = min(p.delay*2, maxRestartDelay)
}

func (p *Plugin) use(ctx context.Context, reset bool, call func(*process) error) error {
	if !p.mu.TryLock() {
		return ErrBusy
	}
	defer p.mu.Unlock()
	if p.closed.Load() || p.ctx.Err() != nil {
		return errors.New("admission: stopped")
	}
	if p.process != nil && p.process.stopped.Load() {
		p.failed()
	}
	if p.process == nil {
		if p.now().Before(p.retry) {
			return errBackoff
		}
		child, err := startProcess(p.ctx, p.id, p.argv, p.dir, p.env)
		if err != nil {
			p.failed()
			return err
		}
		p.process = child
		if p.id == "password" {
			on, err := child.PasswordStatus(ctx)
			if err != nil {
				p.failed()
				return err
			}
			p.enabled.Store(on)
		}
	}
	err := call(p.process)
	if p.process.stopped.Load() {
		p.failed()
	} else if err == nil && reset {
		p.delay = restartDelay
	}
	return err
}

func (p *Plugin) Verify(ctx context.Context, v Verification) (Decision, error) {
	var decision Decision
	err := p.use(ctx, true, func(child *process) error {
		var err error
		decision, err = child.Verify(ctx, v)
		return err
	})
	return decision, err
}

func (p *Plugin) PasswordStatus(ctx context.Context) (bool, error) {
	var on bool
	err := p.use(ctx, false, func(child *process) error {
		var err error
		on, err = child.PasswordStatus(ctx)
		if err == nil {
			p.enabled.Store(on)
		}
		return err
	})
	// During a live call, the latest status is sufficient for discovery. A
	// restart always refreshes it before any verification or password change.
	if errors.Is(err, ErrBusy) {
		return p.enabled.Load(), nil
	}
	return on, err
}

func (p *Plugin) SetPassword(ctx context.Context, password string) (bool, error) {
	var on bool
	err := p.use(ctx, true, func(child *process) error {
		var err error
		on, err = child.SetPassword(ctx, password)
		if err == nil {
			p.enabled.Store(on)
		}
		return err
	})
	return on, err
}

func (p *Plugin) SupportsHTTP() bool { return p.http.Load() }
