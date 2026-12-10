//go:build !windows

package acp

import (
	"context"
	"errors"
	"io"
	"time"

	"github.com/Bowl42/vandra/internal/app/internal/agentprocess"
)

// heldWriter adapts Held.Write to io.Writer without implementing io.Closer,
// so closing Conn locally never closes the held agent's stdin.
type heldWriter struct{ h *agentprocess.Held }

func (w heldWriter) Write(b []byte) (int, error) {
	if err := w.h.Write(b); err != nil {
		return 0, err
	}
	return len(b), nil
}

// StartHeld runs the agent under a holder serving spec and speaks ACP to it.
func StartHeld(ctx context.Context, holder []string, spec agentprocess.Spec, h Handler, opts ConnOptions) (*Process, error) {
	held, err := agentprocess.Hold(ctx, holder, spec)
	if err != nil {
		return nil, err
	}
	return AttachHeld(held, h, opts), nil
}

// AttachHeld speaks ACP over an already-attached holder.
func AttachHeld(h *agentprocess.Held, handler Handler, opts ConnOptions) *Process {
	if opts.OnPin == nil {
		opts.OnPin = func(key string, line []byte) { _ = h.Pin(key, line) }
	}
	if opts.OnUnpin == nil {
		opts.OnUnpin = func(key string) { _ = h.Unpin(key) }
	}
	log := &tail{}
	p := &Process{
		held:      h,
		detachErr: opts.DetachErr,
		exited:    make(chan struct{}),
		log:       log,
	}
	p.closeHeld = func() {
		p.Conn.Close(ErrClosed)
		select {
		case <-h.Done():
			if _, lost := h.Exit(); lost != nil {
				h.Release()
				return
			}
		default:
		}
		go func() { _, _ = io.Copy(io.Discard, h.Output()) }()
		h.CloseInput()
		for _, next := range []func(){h.Terminate, h.Kill, func() { agentprocess.KillAgent(h.Pid) }} {
			select {
			case <-p.exited:
				h.Forget()
				return
			case <-time.After(stopWait):
			}
			next()
		}
		select {
		case <-p.exited:
		case <-time.After(stopWait):
		}
		h.Forget()
	}
	p.Conn = NewConnWith(h.Output(), heldWriter{h}, handler, opts)
	go func() {
		<-p.Done()
		if !p.detached.Load() {
			p.Close()
		}
	}()
	go func() {
		<-h.Done()
		if p.detached.Load() {
			close(p.exited)
			return
		}
		exit, lost := h.Exit()
		if exit.Stderr != "" {
			_, _ = io.WriteString(log, exit.Stderr)
		}
		switch {
		case lost != nil:
			p.exit = lost
		case exit.Status != "":
			p.exit = &ExitError{Err: errors.New(exit.Status), Log: exit.Stderr}
		default:
			p.exit = &ExitError{Err: ErrClosed, Log: exit.Stderr}
		}
		close(p.exited)
		// What it wrote before it ended is read first.
		select {
		case <-p.Done():
		case <-time.After(stopWait):
		}
		p.Conn.Close(p.exit)
	}()
	return p
}
