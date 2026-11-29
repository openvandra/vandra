package app

import (
	"context"

	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

// Commanded is an agent that offers commands: messages starting with "/"
// and a command's name.
type Commanded interface {
	// Commands lists those it offers in any session.
	Commands(ctx context.Context) ([]*apppb.Command, error)
}

// Compactor is an agent that can replace a session's context with a
// summary of it.
type Compactor interface {
	// Compact compacts s's context as a turn of its own, reporting to out
	// as Turn does; cancelling ctx interrupts it.
	Compact(ctx context.Context, s SessionRef, out Output) error
}
