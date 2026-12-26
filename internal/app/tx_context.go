package app

import (
	"context"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
)

type txContextKey struct{}
type actorContextKey struct{}

func withTx(ctx context.Context, tx state.Tx) context.Context {
	return context.WithValue(ctx, txContextKey{}, tx)
}

// WithoutTx returns a context derived from ctx that carries no active
// command transaction, for background goroutines spawned during a command.
func WithoutTx(ctx context.Context) context.Context {
	return context.WithValue(ctx, txContextKey{}, nil)
}

func withActor(ctx context.Context, who *apppb.EventActor) context.Context {
	return context.WithValue(ctx, actorContextKey{}, who)
}

func actorFrom(ctx context.Context) (*apppb.EventActor, bool) {
	who, ok := ctx.Value(actorContextKey{}).(*apppb.EventActor)
	return who, ok && who != nil
}

func txFrom(ctx context.Context) (state.Tx, bool) {
	tx, ok := ctx.Value(txContextKey{}).(state.Tx)
	return tx, ok && tx != nil
}

// update runs fn in the active command's transaction when ctx carries one,
// or opens a new State.Update transaction otherwise (preserving any command
// actor carried in ctx for unlocked commands).
func (a *App) update(ctx context.Context, fn func(state.Tx) error) error {
	if tx, ok := txFrom(ctx); ok {
		return fn(tx)
	}
	who, hasActor := actorFrom(ctx)
	return a.srv.Update(ctx, func(tx state.Tx) error {
		if hasActor {
			defer actAs(tx, who)()
		}
		return fn(tx)
	})
}

// setCallResult attaches result bytes to a command outcome, ignoring the
// sentinel error returned only when in-process unit tests invoke a handler
// with a synthetic state.Call that has no transport result sink.
func setCallResult(c state.Call, res []byte) error {
	if len(res) == 0 {
		return nil
	}
	if err := c.SetResult(res); err != nil && err.Error() != "keywire: SetResult outside a command handler" {
		return err
	}
	return nil
}

func setUnlockedResult(c state.UnlockedCall, res []byte) error {
	if len(res) == 0 {
		return nil
	}
	if err := c.SetResult(res); err != nil && err.Error() != "keywire: SetResult outside a command handler" {
		return err
	}
	return nil
}

// resultCommand wraps a handler returning optional result bytes into a
// state.CommandHandler that records the result with the command outcome.
func resultCommand(fn func(ctx context.Context, peer keywire.Peer, args []byte) ([]byte, error)) state.CommandHandler {
	return acted(func(ctx context.Context, c state.Call) error {
		res, err := fn(ctx, c.Peer, c.Payload)
		if err != nil {
			return err
		}
		return setCallResult(c, res)
	})
}

// unlockedCommand wraps an outside-I/O handler returning optional result bytes
// into a state.UnlockedHandler that runs outside State's write transaction.
func unlockedCommand(fn func(ctx context.Context, peer keywire.Peer, args []byte) ([]byte, error)) state.UnlockedHandler {
	return func(ctx context.Context, c state.UnlockedCall) error {
		ctx = withActor(WithoutTx(ctx), deviceActor(c.Peer))
		res, err := fn(ctx, c.Peer, c.Payload)
		if err != nil {
			return err
		}
		return setUnlockedResult(c, res)
	}
}
