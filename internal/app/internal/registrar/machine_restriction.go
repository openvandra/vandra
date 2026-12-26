package registrar

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"maps"
	"slices"
	"strings"

	"github.com/openvandra/vandra/internal/app/internal/consensus"
)

type Delta struct {
	Retired  bool         `json:",omitempty"`
	Record   *Restriction `json:",omitempty"`
	Evidence Evidence
}

func (m *Machine) Restrictions() Restrictions { return m.restrictions.Clone() }

func (m *Machine) restrict(rev Revision, c Command) Result {
	var d Delta
	if c.Key != InstancePrefix+c.Instance || !field(c.Instance) || !field(c.Generation) || json.Unmarshal(c.Value, &d) != nil {
		return Result{Code: CodeInvalid}
	}
	r := d.Record
	s := &m.restrictions
	old := m.entries[c.Key].Rev
	// A gossip message cannot authorize irreversible retirement.
	if d.Retired {
		return Result{Code: CodeInvalid}
	}
	purge := r != nil && r.Effect == "purge"
	if m.Stale(c.Instance, c.Generation, d) {
		return Result{Code: CodeStaleGen}
	}
	if r == nil || r.Effect == "isolate" {
		key := c.Instance + "/" + c.Generation
		before := s.Cells[key]
		before.Origins = maps.Clone(before.Origins)
		code := s.MergeIsolation(c.Instance, c.Generation, d.Evidence, r)
		if code == CodeOK {
			m.dirty.restrictions = true
			if m.active[c.Instance] == c.Generation {
				m.endCell(rev, c.Instance, c.Generation, before, s.Cells[key])
				old = m.entries[c.Key].Rev
			}
		}
		return Result{Code: code, Revision: old}
	}
	if !r.valid() || r.Instance != c.Instance || r.Generation != c.Generation || d.Evidence.Registrar != nil || d.Evidence.Overflow || len(d.Evidence.Ended) > 0 {
		return Result{Code: CodeInvalid}
	}
	// Placement work may outlive the bounded generation history.
	active := m.ActiveGeneration(c.Instance, c.Generation)
	if !purge && !active {
		return Result{Code: CodeStaleGen}
	}
	key := r.key()
	prev, exists := s.Rows[key]
	if prev.Hi == r.Hi && prev.End {
		r.End = true
	}
	if prev.Hi == r.Hi && prev != *r {
		return Result{Code: CodeConflict}
	}
	if prev.Hi >= r.Hi || r.Effect == "revoke" && s.Blocked(r.Instance, r.Generation) {
		return Result{Code: CodeOK, Revision: old}
	}
	fallback := r.Effect == "revoke" && NeedsEnd(*r, *s)
	if !exists && !s.roomFor(*r) {
		fallback = true
		if r.Effect != "revoke" {
			return Result{Code: CodeFull}
		}
		proof := OverflowProof{Origin: r.Origin, Permission: r.Permission, Hi: r.Hi, At: rev}
		if code := s.MergeIsolation(r.Instance, r.Generation, Evidence{Registrar: &proof}, nil); code != CodeOK {
			return Result{Code: code}
		}
	} else {
		if s.Rows == nil {
			s.Rows = make(map[string]Restriction)
		}
		r.End = fallback
		s.Rows[key] = *r
	}
	m.dirty.restrictions = true
	if !active {
		return Result{Code: CodeOK, Revision: old}
	}
	if fallback {
		return m.end(rev, Command{Instance: r.Instance, Key: GrantPrefix(r.Instance, r.Generation) + r.Permission + "/"})
	}
	m.write(rev, c.Key, m.entries[c.Key].Value)
	return Result{Code: CodeOK, Revision: rev}
}

// Retirement is a separate operation because a truncated list can never
// prove complete coverage. It permanently denies the entire old generation.
type Retirement struct {
	Old         string
	Cell        [32]byte
	Epoch       consensus.Epoch
	Permanent   bool
	AllEvidence bool
	Instance    json.RawMessage
	Ended       []string
}

func (c Isolation) Digest() [32]byte {
	b, _ := json.Marshal(c)
	return sha256.Sum256(b)
}

func (m *Machine) retireOverflow(rev Revision, c Command) Result {
	var a Retirement
	if c.Key != InstancePrefix+c.Instance || !field(c.Instance) || !field(c.Generation) || json.Unmarshal(c.Value, &a) != nil || !field(a.Old) || !a.Permanent || !a.AllEvidence || a.Old == c.Generation {
		return Result{Code: CodeInvalid}
	}
	s := &m.restrictions
	k := c.Instance + "/" + a.Old
	cell, ok := s.Cells[k]
	if !ok || !cell.Overflow || a.Cell != cell.Digest() || a.Epoch != rev.Epoch || c.IfRevision != m.entries[c.Key].Rev {
		return Result{Code: CodeConflict}
	}
	if m.active[c.Instance] != a.Old {
		return m.retireInactive(rev, c, a, cell)
	}
	if s.Blocked(c.Instance, c.Generation) || slices.Contains(cell.Ended, c.Generation) || !slices.Equal(a.Ended, append(slices.Clone(cell.Ended), a.Old)) {
		return Result{Code: CodeInvalid}
	}
	c.Value = a.Instance
	if checkInstance(c) != nil {
		return Result{Code: CodeInvalid}
	}
	if !fitsTombstone(k) || len(s.Retired) >= MaxRetired || !m.fits(c.Key, c.Value) {
		return Result{Code: CodeFull}
	}
	ended, err := m.nextHistory(c.Instance, c.Generation, cell.Ended)
	if err == ErrStaleGeneration {
		return Result{Code: CodeStaleGen}
	}
	if err != nil {
		return Result{Code: CodeFull}
	}
	m.keepHistory(c.Instance, ended)
	if s.Retired == nil {
		s.Retired = make(map[string]bool)
	}
	s.Retired[k] = true
	delete(s.Cells, k)
	m.dirty.restrictions = true
	m.write(rev, c.Key, c.Value)
	m.activate(rev, c)
	return Result{Code: CodeOK, Revision: rev}
}

// retireInactive tombstones an overflowed generation that an ordinary
// replacement already ended. The active generation and its instance stay as
// they are, and the command binds both.
func (m *Machine) retireInactive(rev Revision, c Command, a Retirement, cell Isolation) Result {
	s := &m.restrictions
	k := c.Instance + "/" + a.Old
	current := m.entries[c.Key].Value
	if m.active[c.Instance] != c.Generation || !bytes.Equal(a.Instance, current) {
		return Result{Code: CodeConflict}
	}
	if !slices.Equal(a.Ended, append(slices.Clone(cell.Ended), a.Old)) {
		return Result{Code: CodeInvalid}
	}
	if !fitsTombstone(k) || len(s.Retired) >= MaxRetired {
		return Result{Code: CodeFull}
	}
	if s.Retired == nil {
		s.Retired = make(map[string]bool)
	}
	s.Retired[k] = true
	delete(s.Cells, k)
	m.dirty.restrictions = true
	m.write(rev, c.Key, current)
	return Result{Code: CodeOK, Revision: rev}
}

// Stale reports whether d no longer applies here. A permanent tombstone
// covers every delta but a purge. An ordinary end covers the rest except a
// sticky history overflow: the bounded ended list later forgets the
// generation, so that overflow must replicate and keep it denied.
func (m *Machine) Stale(i, g string, d Delta) bool {
	if d.Record != nil && d.Record.Effect == "purge" {
		return false
	}
	if m.restrictions.Retired[i+"/"+g] {
		return true
	}
	return m.Ended(i, g) && !d.Evidence.Overflow
}

func (d Delta) Valid(i, g string) bool {
	if d.Retired || !field(i) || !field(g) || !d.Evidence.valid() {
		return false
	}
	r := d.Record
	if r == nil {
		return d.Evidence.Registrar != nil
	}
	return r.valid() && r.Instance == i && r.Generation == g && (r.Effect == "isolate" || d.Evidence.Registrar == nil && !d.Evidence.Overflow && len(d.Evidence.Ended) == 0)
}

func (m *Machine) CoversRetirements(held Restrictions) bool {
	for k := range held.Retired {
		if !m.restrictions.Retired[k] {
			return false
		}
	}
	return true
}

// PruneEnded drops evidence for generations this machine has ended. An
// ordinary end never reclaims a sticky history overflow: the bounded ended
// list forgets the generation, so only a permanent tombstone may cover it.
// A tombstone covers its cell whether or not that list still names it.
func (m *Machine) PruneEnded(h *Restrictions) bool {
	changed := false
	for k, r := range h.Rows {
		if r.Effect != "purge" && m.Ended(r.Instance, r.Generation) {
			delete(h.Rows, k)
			changed = true
		}
	}
	for k, c := range h.Cells {
		i, g, _ := strings.Cut(k, "/")
		if m.restrictions.Retired[k] || !c.Overflow && slices.Contains(m.ended[i], g) {
			delete(h.Cells, k)
			changed = true
		}
	}
	return changed
}

// RemoveCovered keeps only obligations missing from the incoming snapshot.
// Grant coverage alone never retires an origin's cumulative record.
func (m *Machine) RemoveCovered(h *Restrictions) error {
	m.PruneEnded(h)
	for k, r := range h.Rows {
		applied := m.restrictions.Rows[k]
		if applied.Hi == r.Hi {
			applied.End = r.End
			if applied != r {
				return ErrConflict
			}
		}
		if applied.Hi >= r.Hi {
			delete(h.Rows, k)
		}
	}
	for k, c := range h.Cells {
		if m.restrictions.Retired[k] || m.restrictions.Cells[k].Dominates(c) {
			delete(h.Cells, k)
		}
	}
	return nil
}
