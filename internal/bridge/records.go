package bridge

import (
	"context"

	"github.com/Bowl42/vandra/internal/apppb"
)

// An engine's agent keeps its own record of each conversation it answers,
// which is what the model read: going on from it, the agent sends the
// model what it sent before, which the model reads from its cache. The
// caller keeps it, not the engine's Node, which so keeps nothing of a
// conversation past its run: the record comes in pieces after answers,
// and goes back when a run, on that Node or another, is to go on from it.
// The engine takes back only what its agent would have written itself.
const (
	// MaxRecord bounds a record kept, and MaxRecordPiece a piece of it.
	MaxRecord      = 64 << 20
	MaxRecordPiece = 4 << 20
	// MaxRecordState bounds what an engine says of the conversation a
	// record holds.
	MaxRecordState = 1 << 20
	// MaxRecordHeads bounds the records kept of a conversation: its own,
	// its subagents' and side requests'.
	MaxRecordHeads = 16
	// MaxRecordPieces bounds the pieces of a record.
	MaxRecordPieces = 16384
	// MaxRecords bounds an answer to a recall.
	MaxRecords = MaxRecordHeads*(MaxRecordState+4096) + MaxRecordPiece
)

// RecordStore is where a caller keeps the records engines give it of one
// conversation: its own store, or the channel to it.
type RecordStore interface {
	// Keep keeps rec, the piece of its record at its offset.
	Keep(ctx context.Context, rec *apppb.BridgeRecord) error
	// Recall gives the heads of the records kept, the most recent first,
	// or a piece of one.
	Recall(ctx context.Context, r *apppb.BridgeRecall) (*apppb.BridgeRecords, error)
}
