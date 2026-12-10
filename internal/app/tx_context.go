package app

import (
	"context"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
)

type txContextKey struct{}

func withTx(ctx context.Context, tx state.Tx) context.Context {
	return context.WithValue(ctx, txContextKey{}, tx)
}

// WithoutTx returns a context derived from ctx that carries no active
// command transaction, for background goroutines spawned during a command.
func WithoutTx(ctx context.Context) context.Context {
	return context.WithValue(ctx, txContextKey{}, nil)
}

func txFrom(ctx context.Context) (state.Tx, bool) {
	tx, ok := ctx.Value(txContextKey{}).(state.Tx)
	return tx, ok && tx != nil
}

// update runs fn in the active command's transaction when ctx carries one,
// or opens a new State.Update transaction otherwise.
func (a *App) update(ctx context.Context, fn func(state.Tx) error) error {
	if tx, ok := txFrom(ctx); ok {
		return fn(tx)
	}
	return a.srv.Update(ctx, fn)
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
