// Package registrar is the boundary to the writer of the Network control
// document: the entries that say which plugins a Network has and their
// grants. Every Node applies what the registrar committed, in order; a
// write that widens what is allowed is committed only by it.
package registrar

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/openvandra/vandra/internal/app/internal/consensus"
)

// Bounds of the control document.
const (
	MaxEntry = 64 << 10
	MaxTotal = 1 << 20
)

var (
	// ErrConflict is a write whose if_revision is not the entry's.
	ErrConflict = errors.New("registrar: revision conflict")
	// ErrStaleGeneration is a grant whose instance generation was not the
	// active one when the registrar applied it.
	ErrStaleGeneration = errors.New("registrar: not the instance's active generation")
	// ErrStaleInstance is a grant checked against an instance entry that
	// changed before the registrar applied it.
	ErrStaleInstance = errors.New("registrar: the instance changed since the grant was checked")
	// ErrReserved is a put to a key only its own command kind writes.
	ErrReserved = errors.New("registrar: key reserved to its command kind")
	// ErrUnavailable is a write the registrar cannot commit now: it is
	// unreachable, or this Node is not fresh.
	ErrUnavailable = errors.New("registrar: unavailable")
	// ErrFull is a write past the document's bounds.
	ErrFull = errors.New("registrar: control document full")
	// ErrOpConflict is an op already used for another command.
	ErrOpConflict = errors.New("registrar: op already used for another command")
	// ErrInvalid is a command the document cannot hold: an unknown kind,
	// an instance entry that does not match its command, an op too long.
	ErrInvalid = errors.New("registrar: invalid command")
)

// Revision is where an entry last changed: the epoch and index of the
// commit that wrote it. A leader change keeps it valid; a revision from
// another epoch's branch never matches one of this. The zero Revision is
// an entry that does not exist.
type Revision struct {
	Epoch consensus.Epoch
	Index uint64
}

// Entry is one versioned entry of the document.
type Entry struct {
	Key      string
	Revision Revision
	Value    []byte
}

func (e Entry) IsGrant() bool { return strings.HasPrefix(e.Key, grantPrefix) }

// Kind is what a command does. Each kind's preconditions are checked when
// the command is applied, on every Node alike, never only when it was
// proposed.
type Kind string

const (
	// KindPut writes Value at Key if the entry is still at IfRevision (zero:
	// absent); a nil Value deletes it.
	KindPut Kind = "put"
	// KindInstance writes an instance's entry at InstancePrefix+Instance,
	// IfRevision as a put, and makes Generation its active generation (""
	// if removed), which the entry's value says too, as a JSON object with
	// "id", "generation" and "removed". The grants of every other
	// generation of the instance end with it. A KindEnd moves the instance
	// entry's revision too, so a write made against an earlier read fails
	// with ErrConflict: its caller reads the entry again and retries.
	KindInstance Kind = "instance"
	// KindGrant writes a grant at Key, replacing one there (a nil Value
	// deletes it), if Generation is Instance's active generation and the
	// instance entry is still at IfRevision, the revision the grant was
	// checked against, when it is applied.
	KindGrant Kind = "grant"
	// KindEnd deletes every grant under Key, a prefix of the active
	// generation's grants, on the preconditions of KindGrant, and in the
	// same step rewrites the instance entry unchanged, so its revision
	// moves on: a grant checked before it no longer applies. It answers
	// the instance entry's new revision.
	KindEnd Kind = "end"
)

// Key prefixes only KindInstance and KindGrant write.
const (
	InstancePrefix = "instance/"
	grantPrefix    = "grant/"
)

// Command is one write to the document.
type Command struct {
	Actor      string `json:",omitempty"`
	Request    string `json:",omitempty"`
	Method     string `json:",omitempty"`
	Call       string `json:",omitempty"`
	Outcome    string `json:",omitempty"`
	Kind       Kind
	Key        string
	IfRevision Revision
	Value      []byte
	// Instance and Generation are what an instance or grant command is
	// of, Generation in hex.
	Instance, Generation string
}

// GrantPrefix is where the grants of an instance generation are kept:
// every key under it names that generation.
func GrantPrefix(instance, generation string) string {
	return grantPrefix + instance + "/" + generation + "/"
}

// Registrar commits and reads entries of the control document.
type Registrar interface {
	Evictions() uint64
	Lookup(ctx context.Context, principal, op string, at int64) (Operation, bool, error)
	Write(ctx context.Context, proposal Proposal) (Result, error)
	// Get answers the entry at key as this Node applied it; a zero
	// Revision if there is none.
	Get(ctx context.Context, key string) (Entry, error)
	// List answers the entries whose key starts with prefix, in key order.
	List(ctx context.Context, prefix string) ([]Entry, error)
	// Commit applies c, answering the new revision once committed and
	// applied here, or the precondition it failed.
	Commit(ctx context.Context, c Command) (Revision, error)
	// Fresh reports whether this Node holds the document recently enough
	// to apply widening writes.
	Fresh() bool
	// StampAge is how old the newest freshness stamp this Node holds is;
	// false if it holds none.
	StampAge() (time.Duration, bool)
}
