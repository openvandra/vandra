package registrar

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"maps"
	"slices"
	"strings"

	"github.com/openvandra/vandra/internal/app/internal/consensus"
)

// Proposal is one log entry's payload: a command and the operation it
// is part of. A retry under the same op meets the same ledger entry.
type Proposal struct {
	// VerifiedDevice binds the authenticated permanent caller to a review.
	VerifiedDevice string `json:"verified_device,omitempty"`
	Op             string `json:"op"`
	Principal      string `json:"principal"`
	// At is when the proposing Node sent it, in Unix milliseconds: the
	// ledger's retention counts from it, the same on every Node.
	At      int64   `json:"at"`
	Command Command `json:"command"`
}

// Encode is the proposal as a log entry.
func (p Proposal) Encode() []byte {
	b, err := json.Marshal(p)
	if err != nil {
		panic(err)
	}
	return b
}

// DecodeProposal reads a log entry; false if it is not a proposal.
func DecodeProposal(b []byte) (Proposal, bool) {
	var p Proposal
	return p, json.Unmarshal(b, &p) == nil && p.Op != "" && p.Principal != ""
}

// Digest identifies what the command asks, whatever op carries it.
func (c Command) Digest() string {
	if c.Request != "" && (c.Kind == KindInstance || c.Kind == KindGrant) {
		c.Value = nil
		c.IfRevision = Revision{}
	}
	if c.Kind == KindDispatch {
		c.Call = ""
	}
	b, err := json.Marshal(c)
	if err != nil {
		panic(err)
	}
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:16])
}

// Result codes: what applying a committed command produced, on every
// Node alike.
const (
	CodeOK         = "ok"
	CodeConflict   = "revision_mismatch"
	CodeStaleGen   = "stale_generation"
	CodeStaleInst  = "stale_instance"
	CodeReserved   = "reserved"
	CodeFull       = "full"
	CodeInvalid    = "invalid"
	CodeOpConflict = "op_conflict"
	CodeLedgerFull = "ledger_full"
)

// Result is the only answer a write gets: what the state machine made of
// it when it applied it.
type Result struct {
	Code     string   `json:"code"`
	Revision Revision `json:"revision"`
	Status   string   `json:"status,omitempty"`
	Call     string   `json:"call,omitempty"`
	Data     string   `json:"data,omitempty"`
}

// Err is the result as the error Commit answers.
func (r Result) Err() error {
	switch r.Code {
	case CodeOK:
		return nil
	case CodeConflict:
		return ErrConflict
	case CodeStaleGen:
		return ErrStaleGeneration
	case CodeStaleInst:
		return ErrStaleInstance
	case CodeReserved:
		return ErrReserved
	case CodeFull:
		return ErrFull
	case CodeOpConflict:
		return ErrOpConflict
	case CodeLedgerFull:
		return ErrLedgerFull
	}
	return ErrInvalid
}

// stored is an entry as the machine keeps it.
type stored struct {
	Rev   Revision `json:"rev"`
	Value []byte   `json:"value"`
}

// Machine is the control document as a replicated state machine: every
// Node applies the same committed proposals in the same order and gets
// the same entries, ledger and results. Every precondition is checked in
// Apply, never when a command is proposed.
type Machine struct {
	Epoch   consensus.Epoch
	Applied uint64
	entries map[string]stored
	// active is each instance's active generation.
	active       map[string]string
	ended        map[string][]string
	total        int
	ledger       ledger
	term         uint64
	restrictions Restrictions
	recovery     *Recovery
	// dirty are the rows changed since the last Flush; chunks is how
	// many rows each bucket was written as.
	dirty        dirty
	chunks       map[string]int
	policyDigest [32]byte
}

// NewMachine is an empty document in epoch.
func NewMachine(epoch consensus.Epoch) *Machine {
	return &Machine{Epoch: epoch, entries: map[string]stored{}, active: map[string]string{}, ledger: newLedger(), dirty: newDirty(), chunks: map[string]int{}}
}

// Get answers the entry at key; a zero Revision if there is none.
func (m *Machine) Get(key string) Entry {
	e, ok := m.entries[key]
	if !ok {
		return Entry{Key: key}
	}
	return Entry{Key: key, Revision: e.Rev, Value: append([]byte(nil), e.Value...)}
}

// AppliedView shares immutable entry bytes but owns its maps.
func (m *Machine) AppliedView() *Machine {
	v := NewMachine(m.Epoch)
	v.Applied = m.Applied
	v.term = m.term
	v.total = m.total
	for k, e := range m.entries {
		v.entries[k] = e
	}
	for k, g := range m.active {
		v.active[k] = g
	}
	v.ended = m.History().Ended
	v.restrictions = m.restrictions.Clone()
	if m.recovery != nil {
		r := *m.recovery
		r.Invitations = maps.Clone(r.Invitations)
		r.Anchors = slices.Clone(r.Anchors)
		r.Suspended = make(map[string]Revision)
		for k, rev := range m.recovery.Suspended {
			r.Suspended[k] = rev
		}
		v.recovery = &r
	}
	return v
}

// List answers the entries under prefix, in key order.
func (m *Machine) List(prefix string) []Entry {
	var out []Entry
	for k := range m.entries {
		if strings.HasPrefix(k, prefix) {
			out = append(out, m.Get(k))
		}
	}
	slices.SortFunc(out, func(a, b Entry) int { return strings.Compare(a.Key, b.Key) })
	return out
}

// Op answers what the ledger recorded for an op, asked by a proposal
// made at at.
func (m *Machine) Op(principal, op string, at int64) (Result, string, bool) {
	e, ok := m.ledger.get(principal, op, at)
	if !ok {
		return Result{}, "", false
	}
	return e.Result, e.Digest, true
}

// Apply applies the proposal committed at index. An op the ledger holds
// is answered from it: its result for the same command, op_conflict for
// another. Indexes already applied are skipped.
func (m *Machine) Apply(index uint64, p Proposal) Result {
	if index <= m.Applied {
		r, _, _ := m.Op(p.Principal, p.Op, p.At)
		return r
	}
	m.Applied = index
	m.dirty.meta = true
	if p.Op == "" || p.Principal == "" || len(p.Op) > MaxOp || len(p.Principal) > MaxOp {
		return Result{Code: CodeInvalid}
	}
	dig := p.Command.Digest()
	m.ledger.advance(p.At)
	if e, ok := m.ledger.get(p.Principal, p.Op, p.At); ok {
		if e.Digest != dig {
			return Result{Code: CodeOpConflict}
		}
		return e.Result
	}
	entry := ledgerEntry{Principal: p.Principal, Op: p.Op, Digest: dig, Kind: p.Command.Kind, Key: p.Command.Key, Index: index, At: p.At}
	return m.execute(entry, p)
}

// Skip moves the applied index past an entry that carries no proposal
// (a leader's empty entry, a configuration change).
func (m *Machine) Skip(index uint64) {
	if index > m.Applied {
		m.Applied, m.dirty.meta = index, true
	}
}

func (m *Machine) run(rev Revision, p Proposal) Result {
	c := p.Command
	if (c.Kind == KindConfirm || c.Kind == KindRetire) && (p.VerifiedDevice == "" || p.VerifiedDevice != p.Principal) {
		return Result{Code: CodeInvalid}
	}
	if len(c.Key)+len(c.Value) > MaxEntry {
		return Result{Code: CodeFull}
	}
	if c.Kind == KindConfirm {
		return m.confirm(rev, c)
	}
	if m.Recovering() && c.Kind != KindEnd && c.Kind != KindRestrict && (c.Kind != KindGrant || c.Value != nil) {
		return Result{Code: CodeReserved}
	}
	switch c.Kind {
	case KindRestrict:
		return m.restrict(rev, c)
	case KindRetire:
		return m.retireOverflow(rev, c)
	case KindPut:
		if strings.HasPrefix(c.Key, InstancePrefix) || strings.HasPrefix(c.Key, grantPrefix) {
			return Result{Code: CodeReserved}
		}
		if m.entries[c.Key].Rev != c.IfRevision {
			return Result{Code: CodeConflict, Revision: m.entries[c.Key].Rev}
		}
	case KindInstance:
		old := m.active[c.Instance]
		if m.restrictions.Blocked(c.Instance, c.Generation) || m.restrictions.Cells[c.Instance+"/"+old].Overflow {
			return Result{Code: CodeReserved}
		}
		if c.Key != InstancePrefix+c.Instance {
			return Result{Code: CodeReserved}
		}
		var instance struct {
			Enabled map[string]uint64 `json:"enabled_after"`
		}
		if json.Unmarshal(c.Value, &instance) != nil || !maps.Equal(instance.Enabled, m.DisableCoverage(c.Instance, c.Generation)) {
			return Result{Code: CodeInvalid}
		}
		if checkInstance(c) != nil {
			return Result{Code: CodeInvalid}
		}
		if m.entries[c.Key].Rev != c.IfRevision {
			return Result{Code: CodeConflict, Revision: m.entries[c.Key].Rev}
		}
	case KindGrant, KindEnd:
		if c.Generation == "" || m.active[c.Instance] != c.Generation || !strings.HasPrefix(c.Key, GrantPrefix(c.Instance, c.Generation)) {
			return Result{Code: CodeStaleGen}
		}
		if m.entries[InstancePrefix+c.Instance].Rev != c.IfRevision {
			return Result{Code: CodeStaleInst}
		}
		if c.Kind == KindEnd {
			return m.end(rev, c)
		}
		if c.Value != nil && m.restrictions.Blocked(c.Instance, c.Generation) {
			return Result{Code: CodeReserved}
		}
	default:
		return Result{Code: CodeInvalid}
	}
	if !m.fits(c.Key, c.Value) {
		return Result{Code: CodeFull}
	}
	if c.Kind == KindInstance {
		key := c.Instance + "/" + m.active[c.Instance]
		ended, err := m.nextHistory(c.Instance, c.Generation, m.restrictions.Cells[key].Ended)
		if err == ErrStaleGeneration {
			return Result{Code: CodeStaleGen}
		}
		if err != nil {
			return Result{Code: CodeFull}
		}
		m.keepHistory(c.Instance, ended)
		if m.active[c.Instance] != c.Generation {
			delete(m.restrictions.Cells, key)
			m.PruneEnded(&m.restrictions)
		}
	}
	m.write(rev, c.Key, c.Value)
	if c.Kind == KindInstance {
		m.activate(rev, c)
	}
	return Result{Code: CodeOK, Revision: rev}
}

// activate makes c's generation the instance's active one and ends the
// grants of every other.
func (m *Machine) activate(rev Revision, c Command) {
	m.active[c.Instance] = c.Generation
	if c.Generation == "" {
		delete(m.active, c.Instance)
	}
	m.dirty.meta = true
	keep := GrantPrefix(c.Instance, c.Generation)
	for k := range m.entries {
		if strings.HasPrefix(k, grantPrefix+c.Instance+"/") && (c.Generation == "" || !strings.HasPrefix(k, keep)) {
			m.write(rev, k, nil)
		}
	}
}

// end applies a KindEnd whose preconditions held.
func (m *Machine) end(rev Revision, c Command) Result {
	if c.Value != nil {
		return Result{Code: CodeInvalid}
	}
	for k := range m.entries {
		if strings.HasPrefix(k, c.Key) {
			m.write(rev, k, nil)
		}
	}
	key := InstancePrefix + c.Instance
	m.write(rev, key, m.entries[key].Value)
	return Result{Code: CodeOK, Revision: rev}
}

// fits reports whether value at key keeps the document in its bound.
func (m *Machine) fits(key string, value []byte) bool {
	old, ok := m.entries[key]
	size := m.total
	if ok {
		size -= len(key) + len(old.Value)
	}
	return size+len(key)+len(value) <= MaxTotal
}

func (m *Machine) write(rev Revision, key string, value []byte) {
	if m.recovery != nil && strings.HasPrefix(key, grantPrefix) {
		delete(m.recovery.Suspended, key)
		m.dirty.restrictions = true
	}
	if old, ok := m.entries[key]; ok {
		m.total -= len(key) + len(old.Value)
	}
	m.dirty.entries[key] = true
	if value == nil {
		delete(m.entries, key)
		return
	}
	m.entries[key] = stored{Rev: rev, Value: append([]byte(nil), value...)}
	m.total += len(key) + len(value)
}

// Hash covers the replicated state only, not the index it is taken at,
// so two Nodes compare it at the same index.
func (m *Machine) Hash() [32]byte {
	s := m.snapshot()
	s.Applied = 0
	b, err := json.Marshal(s)
	if err != nil {
		panic(err)
	}
	return sha256.Sum256(b)
}

// Ledger eviction enforces the reserved ledger charge independently. For
// plain writes the only growing sections are payload and entry framing.
func (m *Machine) preflight(index uint64, p Proposal) Result {
	rev := Revision{Epoch: m.Epoch, Index: index}
	if p.Command.Kind == KindPut {
		if _, exists := m.entries[p.Command.Key]; !exists && p.Command.Value != nil && (len(m.entries)+1+ledgerEntries)*32+128 > 2<<20 {
			return Result{Code: CodeFull}
		}
		return m.run(rev, p)
	}
	v := m.AppliedView()
	v.ledger = m.ledger
	v.chunks = m.chunks
	v.policyDigest = m.policyDigest
	v.dirty = m.dirty
	v.dirty.entries = maps.Clone(m.dirty.entries)
	result := v.run(rev, p)
	if result.Code != CodeOK {
		return result
	}
	if !v.fitsWire() {
		return Result{Code: CodeFull}
	}
	*m = *v
	return result
}
