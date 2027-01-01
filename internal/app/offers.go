package app

import (
	"context"

	"github.com/openvandra/vandra/internal/apppb"
)

// Commanded is an agent that offers commands: messages starting with "/"
// and a command's name.
type Commanded interface {
	// Commands lists those it offers in any session.
	Commands(ctx context.Context) ([]*apppb.Command, error)
}

// ClaudeMemory is a Claude Code plugin that accepts per-session auto memory settings.
type ClaudeMemory interface {
	Agent
	SupportsClaudeMemory()
}

// Forking is an agent that, on a session's first turn, continues a copy
// of its session ForkFrom cut through item ForkAt (all of it, if empty),
// binding the copy. A session is copied, or taken back, only on one.
type Forking interface {
	Agent
	Forks()
	// PrepareRewind refuses while s's process carries work, and retires
	// an idle process before the Node changes the conversation it runs.
	PrepareRewind(s SessionRef) error
}

// Compactor is an agent that can replace a session's context with a
// summary of it.
type Compactor interface {
	// Compact compacts s's context as a turn of its own, reporting to out
	// as Turn does; cancelling ctx interrupts it.
	Compact(ctx context.Context, s SessionRef, out Output) error
}

// A ModelIndependentCompactor does not use the session's chat model
// to compact, so removing that model need not prevent compaction.
type ModelIndependentCompactor interface {
	Compactor
	CompactsWithoutChatModel()
}

// IdleCompactor supplies main-request measurements, reports native
// boundaries from a fresh meter over the current turn. The Node issues
// compaction commands. Agents suppress native triggers where supported.
type IdleCompactor interface {
	Agent
	Compactor
	Metered
	SupportsIdleCompact()
}

// CompactionMeter keeps repeated measurements separate from billed usage.
func CompactionMeter(a Metered) Meter {
	if distinct, ok := a.(interface{ CompactionMeter() Meter }); ok {
		return distinct.CompactionMeter()
	}
	return a.Meter()
}

// InstructedCompactor accepts guidance for what the summary should retain.
type InstructedCompactor interface {
	Compactor
	CompactWithInstructions(ctx context.Context, s SessionRef, out Output, instructions string) error
}
