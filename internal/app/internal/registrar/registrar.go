// Package registrar is the boundary to the writer of the Network control
// document: the entries that say which plugins a Network has, their
// grants and what devices may confirm. Every Node applies what the
// registrar committed, in order; a write that widens what is allowed is
// committed only by it.
package registrar

import (
	"context"
	"errors"
)

// Bounds of the control document.
const (
	MaxEntry = 64 << 10
	MaxTotal = 1 << 20
)

var (
	// ErrConflict is a write whose if_revision is not the entry's.
	ErrConflict = errors.New("registrar: revision conflict")
	// ErrUnavailable is a write the registrar cannot commit now: it is
	// unreachable, or this Node is not fresh.
	ErrUnavailable = errors.New("registrar: unavailable")
	// ErrFull is a write past the document's bounds.
	ErrFull = errors.New("registrar: control document full")
)

// Entry is one versioned entry of the document. Revision 0 is an entry
// that does not exist.
type Entry struct {
	Key      string
	Revision uint64
	Value    []byte
}

// Registrar commits and reads entries of the control document.
type Registrar interface {
	// Get answers the entry at key as this Node applied it; Revision 0 if
	// there is none.
	Get(ctx context.Context, key string) (Entry, error)
	// List answers the entries whose key starts with prefix, in key order.
	List(ctx context.Context, prefix string) ([]Entry, error)
	// Commit writes value at key if the entry is still at ifRevision (0:
	// absent), answering the new revision once committed and applied
	// here. A nil value deletes the entry.
	Commit(ctx context.Context, key string, ifRevision uint64, value []byte) (uint64, error)
	// Fresh reports whether this Node holds the document recently enough
	// to apply widening writes.
	Fresh() bool
}
