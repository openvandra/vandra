package registrar

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/openvandra/vandra/internal/app/internal/consensus"
)

// The machine is kept in the Node's store as rows of one collection: its
// state, and its entries and ledger hashed into buckets. A bucket is
// written whole when anything in it changed, split into chunks under the
// store's bound on a row, so a batch writes few rows and installing a
// snapshot writes a bounded number however many entries it holds.
const (
	Collection = "registrar"
	buckets    = 64
	chunkSize  = 256 << 10
	metaRow    = "meta"
)

func bucketOf(s string) int {
	h := fnv.New32a()
	h.Write([]byte(s))
	return int(h.Sum32() % buckets)
}

// Tx is the store transaction a batch of entries is applied in, with the
// applied index.
type Tx interface {
	Put(collection, id string, data []byte) error
	Delete(collection, id string) error
	Drop(collection string) error
}

type dirty struct {
	restrictions bool
	meta         bool
	entries      map[string]bool
	ledger       map[int]bool
}

func newDirty() dirty { return dirty{entries: map[string]bool{}, ledger: map[int]bool{}} }

// state is the machine's own row.
type state struct {
	Term    uint64            `json:"term,omitempty"`
	Epoch   consensus.Epoch   `json:"epoch"`
	Applied uint64            `json:"applied"`
	Clock   int64             `json:"clock"`
	Active  map[string]string `json:"active"`
	// Chunks is how many rows each bucket holds.
	Chunks       map[string]int `json:"chunks"`
	PolicyDigest [32]byte       `json:"policy_digest"`
}

// StoredGeneration reads the active generation in the caller's store
// transaction. The applied image and the restriction overlay take their
// own locks before opening transactions, so it must not lock either.
func StoredGeneration(get func(string, string) ([]byte, bool, error), instance string) (string, error) {
	b, ok, err := get(Collection, metaRow)
	if err != nil {
		return "", err
	}
	var s state
	if !ok || json.Unmarshal(b, &s) != nil {
		return "", ErrUnavailable
	}
	return s.Active[instance], nil
}

// Flush writes what changed since the last Flush.
func (m *Machine) Flush(tx Tx) error {
	if m.chunks["r00"] == 0 {
		m.dirty.restrictions = true
	}
	if m.dirty.restrictions {
		if err := putBucket(m, tx, "h", 0, []map[string][]string{m.ended}); err != nil {
			return err
		}
		if err := putBucket(m, tx, "p", 0, []*Recovery{m.recovery}); err != nil {
			return err
		}
		if err := putChunks(m, tx, "r00", m.restrictions.Encode()); err != nil {
			return err
		}
	}
	eb := map[int]bool{}
	for k := range m.dirty.entries {
		eb[bucketOf(k)] = true
	}
	for b := range eb {
		if err := putBucket(m, tx, "e", b, m.entryBucket(b)); err != nil {
			return err
		}
	}
	for b := range m.dirty.ledger {
		if err := putBucket(m, tx, "l", b, m.ledgerBucket(b)); err != nil {
			return err
		}
	}
	if m.dirty.restrictions || m.dirty.meta || len(eb) > 0 || len(m.dirty.ledger) > 0 {
		if err := m.putMeta(tx); err != nil {
			return err
		}
	}
	m.dirty = newDirty()
	return nil
}

// Save replaces every row with the machine's state, as installing a
// snapshot does.
func (m *Machine) Save(tx Tx) error {
	if err := tx.Drop(Collection); err != nil {
		return err
	}
	m.chunks = map[string]int{}
	if err := putBucket(m, tx, "h", 0, []map[string][]string{m.ended}); err != nil {
		return err
	}
	if err := putBucket(m, tx, "p", 0, []*Recovery{m.recovery}); err != nil {
		return err
	}
	if err := putChunks(m, tx, "r00", m.restrictions.Encode()); err != nil {
		return err
	}
	for b := range buckets {
		if err := putBucket(m, tx, "e", b, m.entryBucket(b)); err != nil {
			return err
		}
		if err := putBucket(m, tx, "l", b, m.ledgerBucket(b)); err != nil {
			return err
		}
	}
	m.dirty = newDirty()
	return m.putMeta(tx)
}

func (m *Machine) putMeta(tx Tx) error {
	b, err := json.Marshal(state{Epoch: m.Epoch, Term: m.term, Applied: m.Applied, Clock: m.ledger.clock, Active: m.active, Chunks: m.chunks, PolicyDigest: m.policyDigest})
	if err != nil {
		return err
	}
	return tx.Put(Collection, metaRow, b)
}

// keyed is an entry in a bucket's row.
type keyed struct {
	Key string `json:"key"`
	stored
}

func (m *Machine) entryBucket(b int) []keyed {
	var out []keyed
	for k, e := range m.entries {
		if bucketOf(k) == b {
			out = append(out, keyed{k, e})
		}
	}
	slices.SortFunc(out, func(x, y keyed) int { return strings.Compare(x.Key, y.Key) })
	return out
}

func (m *Machine) ledgerBucket(b int) []ledgerEntry {
	var out []ledgerEntry
	for _, e := range m.ledger.list() {
		if bucketOf(e.Principal+"\x00"+e.Op) == b {
			out = append(out, e)
		}
	}
	return out
}

// putBucket writes a bucket as rows of at most chunkSize, none if it is
// empty, and deletes the rows it no longer needs.
func putBucket[T any](m *Machine, tx Tx, kind string, b int, v []T) error {
	var data []byte
	if len(v) > 0 {
		var err error
		if data, err = json.Marshal(v); err != nil {
			return err
		}
	}
	return putChunks(m, tx, fmt.Sprintf("%s%02x", kind, b), data)
}

func putChunks(m *Machine, tx Tx, name string, data []byte) error {
	// Snapshot-only members have no local creation decision. Bind the
	// exact policy bytes in the same transaction as their applied index.
	if name == "p00" {
		m.policyDigest = sha256.Sum256(data)
	}
	n := 0
	for ; len(data) > 0; n++ {
		c := data[:min(len(data), chunkSize)]
		data = data[len(c):]
		if err := tx.Put(Collection, name+"/"+strconv.Itoa(n), c); err != nil {
			return err
		}
	}
	for i := n; i < m.chunks[name]; i++ {
		if err := tx.Delete(Collection, name+"/"+strconv.Itoa(i)); err != nil {
			return err
		}
	}
	m.chunks[name] = n
	return nil
}

func validateManifest(chunks map[string]int, rows map[string][]byte) error {
	for name, count := range chunks {
		switch name {
		case "p00", "h00", "r00":
			if count < 1 {
				return ErrInvalid
			}
		default:
			if len(name) != 3 || (name[0] != 'e' && name[0] != 'l') {
				return ErrInvalid
			}
			bucket, err := strconv.ParseUint(name[1:], 16, 8)
			if err != nil || bucket >= buckets || name != strings.ToLower(name) {
				return ErrInvalid
			}
		}
		if count < 0 || count > 2*snapshotLimit/chunkSize {
			return ErrInvalid
		}
	}
	for key, part := range rows {
		name, suffix, chunk := strings.Cut(key, "/")
		if !chunk {
			continue
		}
		i, err := strconv.Atoi(suffix)
		if err != nil || i < 0 || strconv.Itoa(i) != suffix || i >= chunks[name] || len(part) == 0 || len(part) > chunkSize || (i+1 < chunks[name] && len(part) != chunkSize) {
			return ErrInvalid
		}
	}
	return nil
}

// LoadMachine rebuilds a machine from its rows; false if there are none.
func LoadMachine(rows map[string][]byte) (*Machine, bool, error) {
	mb, ok := rows[metaRow]
	if !ok {
		return nil, false, validateManifest(nil, rows)
	}
	var st state
	if err := json.Unmarshal(mb, &st); err != nil {
		return nil, false, err
	}
	if st.Chunks["p00"] < 1 || st.Chunks["h00"] < 1 || st.Chunks["r00"] < 1 {
		return nil, false, ErrInvalid
	}
	if err := validateManifest(st.Chunks, rows); err != nil {
		return nil, false, err
	}
	m := NewMachine(st.Epoch)
	m.term = st.Term
	m.Applied, m.active, m.chunks = st.Applied, st.Active, st.Chunks
	if m.active == nil {
		m.active = map[string]string{}
	}
	if m.chunks == nil {
		m.chunks = map[string]int{}
	}
	var ledger []ledgerEntry
	for _, name := range slices.Sorted(maps.Keys(m.chunks)) {
		var data []byte
		for i := range m.chunks[name] {
			c, ok := rows[name+"/"+strconv.Itoa(i)]
			if !ok {
				return nil, false, fmt.Errorf("registrar: row %s/%d missing", name, i)
			}
			data = append(data, c...)
		}
		if len(data) == 0 {
			continue
		}
		switch {
		case name == "h00":
			var history []map[string][]string
			if len(data) > 512<<10 || json.Unmarshal(data, &history) != nil || len(history) != 1 {
				return nil, false, ErrInvalid
			}
			m.ended = history[0]
		case name == "p00":
			m.policyDigest = sha256.Sum256(data)
			if m.policyDigest != st.PolicyDigest {
				return nil, false, ErrInvalid
			}
			var policies []*Recovery
			if len(data) > 2<<20 || json.Unmarshal(data, &policies) != nil || len(policies) != 1 {
				return nil, false, ErrInvalid
			}
			m.recovery = policies[0]
		case name == "r00":
			rs, err := DecodeRestrictions(data)
			if err != nil {
				return nil, false, err
			}
			m.restrictions = rs
		case strings.HasPrefix(name, "e"):
			var es []keyed
			if err := json.Unmarshal(data, &es); err != nil {
				return nil, false, err
			}
			for _, e := range es {
				if _, duplicate := m.entries[e.Key]; duplicate || name != fmt.Sprintf("e%02x", bucketOf(e.Key)) {
					return nil, false, ErrInvalid
				}
				m.entries[e.Key] = e.stored
				m.total += len(e.Key) + len(e.Value)
			}
		case strings.HasPrefix(name, "l"):
			var es []ledgerEntry
			if err := json.Unmarshal(data, &es); err != nil {
				return nil, false, err
			}
			ledger = append(ledger, es...)
		}
	}
	if !m.History().Valid() || m.total > MaxTotal {
		return nil, false, ErrInvalid
	}
	m.ledger.load(ledger, st.Clock)
	if err := m.validateLedger(); err != nil {
		return nil, false, err
	}
	if !m.fitsWire() || len(m.ledger.entries) != len(ledger) {
		return nil, false, ErrInvalid
	}
	return m, true, nil
}

// snapshot is the machine as one value: what a snapshot blob holds and
// what its hash covers.
type snapshot struct {
	Ended        map[string][]string `json:"ended,omitempty"`
	Recovery     *Recovery           `json:"recovery,omitempty"`
	Restrictions *Restrictions       `json:"restrictions,omitempty"`
	Term         uint64              `json:"term,omitempty"`
	Epoch        consensus.Epoch     `json:"epoch"`
	Applied      uint64              `json:"applied"`
	Clock        int64               `json:"clock"`
	Active       map[string]string   `json:"active"`
	Entries      map[string]stored   `json:"entries"`
	Ledger       []ledgerEntry       `json:"ledger"`
}

func (m *Machine) snapshot() snapshot {
	s := snapshot{Ended: m.ended, Epoch: m.Epoch, Term: m.term, Applied: m.Applied, Clock: m.ledger.clock, Active: m.active, Entries: m.entries, Ledger: m.ledger.list()}
	if len(m.restrictions.Rows)+len(m.restrictions.Cells)+len(m.restrictions.Retired) > 0 {
		s.Restrictions = &m.restrictions
	}
	s.Recovery = m.recovery
	return s
}

// DecodeMachine reads a snapshot blob.
func DecodeMachine(b []byte) (*Machine, error) {
	if len(b) > 16<<20 {
		return nil, ErrFull
	}
	if bytes.HasPrefix(b, []byte("M2")) {
		return decodeWire(b[2:])
	}
	var s snapshot
	var restrictions *Restrictions
	if bytes.HasPrefix(b, []byte("M1")) {
		if len(b) < 6 {
			return nil, ErrInvalid
		}
		n := int(binary.BigEndian.Uint32(b[2:6]))
		if n < 0 || n > len(b)-6 {
			return nil, ErrInvalid
		}
		rs, err := DecodeRestrictions(b[6+n:])
		if err != nil {
			return nil, err
		}
		restrictions = &rs
		b = b[6 : 6+n]
	}
	if err := json.Unmarshal(b, &s); err != nil {
		return nil, err
	}
	if s.Restrictions != nil {
		return nil, ErrInvalid
	}
	s.Restrictions = restrictions
	m := NewMachine(s.Epoch)
	m.term = s.Term
	m.recovery = s.Recovery
	if s.Restrictions != nil {
		if !s.Restrictions.valid() {
			return nil, ErrInvalid
		}
		m.restrictions = *s.Restrictions
	}
	m.Applied, m.ledger.clock = s.Applied, s.Clock
	if s.Active != nil {
		m.active = s.Active
	}
	m.ended = s.Ended
	if !m.History().Valid() {
		return nil, ErrInvalid
	}
	for k, e := range s.Entries {
		m.entries[k] = e
		m.total += len(k) + len(e.Value)
	}
	if m.total > MaxTotal {
		return nil, fmt.Errorf("registrar: snapshot over %d bytes", MaxTotal)
	}
	m.ledger.load(s.Ledger, s.Clock)
	if err := m.validateLedger(); err != nil {
		return nil, err
	}
	if !m.fitsWire() || len(m.ledger.entries) != len(s.Ledger) {
		return nil, ErrInvalid
	}
	return m, nil
}
