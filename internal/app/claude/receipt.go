package claude

import (
	"context"
	"errors"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/internal/agentprocess"
)

// acknowledge persists a new execution receipt for s's turn beside its
// process's holder, then gives it to out, before the prompt is sent.
func (a *Agent) acknowledge(s app.SessionRef, out app.Output) error {
	r, ok := out.(app.ReceiptRecorder)
	if !ok {
		return nil
	}
	socket, err := a.socket(s.ID)
	if err != nil {
		return err
	}
	return agentprocess.Acknowledge(socket, r.Receipt)
}

// forget clears the receipt kept beside s's process: it answers for no
// execution, as at rest, or in a turn it was not acknowledged for.
func (a *Agent) forget(s app.SessionRef) error {
	socket, err := a.socket(s.ID)
	if err != nil {
		return err
	}
	return agentprocess.ClearReceipt(socket)
}

// ended forgets the receipt of s's execution once it has ended, before
// its process rests. One left running, for the next Node or as the Node
// lost track of it, keeps it.
func (a *Agent) ended(ctx context.Context, s app.SessionRef, err error) {
	if !leftRunning(ctx, err) {
		_ = a.forget(s)
	}
}

// leftRunning says whether a turn that came to err was let go of
// still running.
func leftRunning(ctx context.Context, err error) bool {
	return errors.Is(context.Cause(ctx), app.ErrDetached) || errors.Is(err, app.ErrDetached) || errors.Is(err, app.ErrLostTrack)
}

// held says whether the receipt kept beside socket is the one s's turn
// was acknowledged with, before anything of the process is touched. A
// turn without one is not checked.
func held(socket string, s app.SessionRef) error {
	if s.Receipt == "" {
		return nil
	}
	same, err := agentprocess.Holds(socket, s.Receipt)
	if err == nil && !same {
		return app.ErrReceiptMismatch
	}
	return err
}

// vouch gives out the receipt of s's turn, once the process holding it is
// found in that turn, before anything else of the turn.
func vouch(s app.SessionRef, out app.Output) error {
	if s.Receipt == "" {
		return nil
	}
	r, ok := out.(app.ReceiptRecorder)
	if !ok {
		return app.ErrReceiptMismatch
	}
	return r.Receipt(s.Receipt)
}
