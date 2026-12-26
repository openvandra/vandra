package registrar

import (
	"encoding/binary"
	"encoding/json"
	"maps"
	"math"
	"slices"

	"github.com/openvandra/vandra/internal/app/internal/consensus"
)

const snapshotLimit = 16 << 20

// Entry bytes are opaque. Only metadata uses JSON, charged together with
// retirement keys. The framing charge is 32 bytes per document entry.
type wire []byte

func (w *wire) number(v uint64) { *w = binary.BigEndian.AppendUint64(*w, v) }
func (w *wire) blob(v []byte) {
	*w = binary.BigEndian.AppendUint32(*w, uint32(len(v)))
	*w = append(*w, v...)
}
func (w *wire) revision(r Revision) { w.number(r.Epoch.N); w.number(r.Epoch.Node); w.number(r.Index) }
func (m *Machine) header() snapshot {
	return snapshot{Epoch: m.Epoch, Term: m.term, Applied: m.Applied, Clock: m.ledger.clock, Active: m.active, Ended: m.ended, Recovery: m.recovery}
}
func (m *Machine) fitsWire() bool {
	// The term, index and clock move without this check, so they are charged
	// at their longest: what fits once fits whatever they become.
	s := m.header()
	s.Term, s.Applied, s.Clock = math.MaxUint64, math.MaxUint64, math.MinInt64
	b, _ := json.Marshal(s)
	meta := len(b)
	// A committed configuration cannot fail for lack of bytes. Reserve all
	// 256 identities with maximal decimal Raft, removal and epoch fields.
	if m.recovery != nil {
		if len(m.recovery.Invitations) > 256 {
			return false
		}
		table, _ := json.Marshal(m.recovery.Invitations)
		meta += 256*192 + 32 - len(table)
	}
	for k := range m.restrictions.Retired {
		b, _ := json.Marshal(k)
		meta += 2 + len(b)
	}
	// A ledger record is charged its JSON form, which is longer than the
	// strings, twelve length prefixes and five integers it is here. A pending
	// or unknown one is charged room for its outcome too, so settling it
	// always fits. The 32 bytes per record below are to spare.
	return meta <= 2<<20 && m.total <= MaxTotal && len(m.entries)*32+ledgerEntries*32+128 <= 2<<20 && m.ledger.bytes <= ledgerBytes && len(m.ledger.entries) <= ledgerEntries && m.restrictions.valid()
}
func (m *Machine) Encode() []byte {
	if !m.fitsWire() {
		return nil
	}
	meta, _ := json.Marshal(m.header())
	w := wire("M2")
	w.blob(meta)
	w.blob(m.restrictions.Encode())
	w.number(uint64(len(m.entries)))
	for _, k := range slices.Sorted(maps.Keys(m.entries)) {
		e := m.entries[k]
		w.blob([]byte(k))
		w.revision(e.Rev)
		w.blob(e.Value)
	}
	w.number(uint64(len(m.ledger.order)))
	for _, k := range m.ledger.order {
		e := m.ledger.entries[k]
		for _, v := range []string{e.Principal, e.Op, e.Digest, string(e.Kind), e.Key, e.Result.Code, e.Actor, e.Method, e.Generation, e.Result.Status, e.Result.Call, e.Result.Data} {
			w.blob([]byte(v))
		}
		w.number(e.Index)
		w.number(uint64(e.At))
		w.revision(e.Result.Revision)
	}
	if len(w) > snapshotLimit {
		return nil
	}
	return w
}

type reader struct {
	data []byte
	bad  bool
}

func (r *reader) take(n int) []byte {
	if n < 0 || n > len(r.data) {
		r.bad = true
		return nil
	}
	b := r.data[:n]
	r.data = r.data[n:]
	return b
}
func (r *reader) number() uint64 {
	b := r.take(8)
	if r.bad {
		return 0
	}
	return binary.BigEndian.Uint64(b)
}
func (r *reader) blob() []byte {
	b := r.take(4)
	if r.bad {
		return nil
	}
	return r.take(int(binary.BigEndian.Uint32(b)))
}
func (r *reader) revision() Revision {
	return Revision{Epoch: consensus.Epoch{N: r.number(), Node: r.number()}, Index: r.number()}
}
func decodeWire(data []byte) (*Machine, error) {
	r := reader{data: data}
	var s snapshot
	meta := r.blob()
	if len(meta) > 2<<20 || json.Unmarshal(meta, &s) != nil || s.Entries != nil || s.Restrictions != nil || s.Ledger != nil {
		return nil, ErrInvalid
	}
	h, err := DecodeRestrictions(r.blob())
	if err != nil {
		return nil, err
	}
	m := NewMachine(s.Epoch)
	m.term = s.Term
	m.Applied = s.Applied
	m.ended = s.Ended
	m.recovery = s.Recovery
	m.restrictions = h
	maps.Copy(m.active, s.Active)
	count := r.number()
	if count > 1<<16 {
		return nil, ErrFull
	}
	for range count {
		k := string(r.blob())
		e := stored{Rev: r.revision(), Value: slices.Clone(r.blob())}
		if _, dup := m.entries[k]; dup || r.bad || len(k)+len(e.Value) > MaxEntry {
			return nil, ErrInvalid
		}
		m.total += len(k) + len(e.Value)
		m.entries[k] = e
	}
	count = r.number()
	if count > ledgerEntries {
		return nil, ErrFull
	}
	var entries []ledgerEntry
	for range count {
		e := ledgerEntry{Principal: string(r.blob()), Op: string(r.blob()), Digest: string(r.blob()), Kind: Kind(r.blob()), Key: string(r.blob())}
		e.Result.Code = string(r.blob())
		e.Actor, e.Method, e.Generation = string(r.blob()), string(r.blob()), string(r.blob())
		e.Result.Status, e.Result.Call, e.Result.Data = string(r.blob()), string(r.blob()), string(r.blob())
		e.Index = r.number()
		e.At = int64(r.number())
		e.Result.Revision = r.revision()
		if r.bad || len(e.Result.Code) > 32 || len(e.Principal) > MaxOp || len(e.Op) > MaxOp || e.Index > m.Applied {
			return nil, ErrInvalid
		}
		entries = append(entries, e)
	}
	m.ledger.load(entries, s.Clock)
	if r.bad || len(r.data) != 0 || len(m.ledger.entries) != len(entries) || !m.History().Valid() || !m.fitsWire() {
		return nil, ErrInvalid
	}
	if err := m.validateLedger(); err != nil {
		return nil, err
	}
	return m, nil
}

// Freeze copies the mutable indexes. Values and ledger entries are immutable.
func (m *Machine) Freeze() *Machine {
	v := m.AppliedView()
	v.total = m.total
	v.ledger.load(m.ledger.list(), m.ledger.clock)
	return v
}
