package registrar

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"unicode/utf8"
)

const (
	KindRestrict    Kind = "restrict"
	KindRetire      Kind = "retire"
	MaxRestrictions      = 6144
	MaxOrdinary          = 4096
	MaxCells             = 32
	MaxOrigins           = 256
	MaxRetired           = 4096
)

// Restriction is cumulative for one origin and effect. Coverage lives in
// the grant, so it disappears if recovery discards that grant.
type Restriction struct {
	Instance, Generation string
	Effect, Permission   string
	Origin               string
	Hi                   uint64
	At                   int64
	By, Op               string
	End                  bool   `json:",omitempty"`
	PermissionHi         uint64 `json:",omitempty"`
}

type OverflowProof struct {
	Origin, Permission string
	Hi                 uint64
	At                 Revision
}

type Evidence struct {
	Ended     []string       `json:",omitempty"`
	Overflow  bool           `json:",omitempty"`
	Registrar *OverflowProof `json:",omitempty"`
}

type Isolation struct {
	Evidence
	Origins map[string]Restriction `json:",omitempty"`
}

type Restrictions struct {
	Rows    map[string]Restriction `json:",omitempty"`
	Cells   map[string]Isolation   `json:",omitempty"`
	Retired map[string]bool        `json:",omitempty"`
}

func field(s string) bool {
	return s != "" && len(s) <= 128 && utf8.ValidString(s) && !strings.ContainsAny(s, "/\x00")
}

func (r Restriction) key() string {
	return r.Instance + "/" + r.Generation + "/" + r.Effect + "/" + r.Permission + "/" + r.Origin
}

func (r Restriction) valid() bool {
	if r.End && r.Effect != "revoke" {
		return false
	}
	if !field(r.Instance) || !field(r.Generation) || !field(r.Origin) || r.Hi == 0 || len(r.Op) > MaxOp || len(r.By) > MaxOp {
		return false
	}
	b, err := json.Marshal(r)
	if err != nil || len(b) > 510 {
		return false
	}
	switch r.Effect {
	case "isolate":
		return len(b) <= 478 && (r.Permission == "" && r.PermissionHi == 0 || field(r.Permission) && r.PermissionHi > 0)
	case "revoke":
		return field(r.Permission) && r.PermissionHi == 0
	case "disable", "purge":
		return r.Permission == "" && r.PermissionHi == 0
	}
	return false
}

func earlier(a, b *OverflowProof) bool {
	if a == nil {
		return false
	}
	if b == nil {
		return true
	}
	if a.At.Epoch != b.At.Epoch {
		return a.At.Epoch.Less(b.At.Epoch)
	}
	if a.At.Index != b.At.Index {
		return a.At.Index < b.At.Index
	}
	if a.Origin != b.Origin {
		return a.Origin < b.Origin
	}
	if a.Permission != b.Permission {
		return a.Permission < b.Permission
	}
	return a.Hi < b.Hi
}

// Join summarizes even lower-watermark evidence. Once truncated, no
// enumeration of the remaining IDs can undo the denial.
func (e Evidence) Join(other Evidence) Evidence {
	ids := append(slices.Clone(e.Ended), other.Ended...)
	slices.Sort(ids)
	ids = slices.Compact(ids)
	e.Overflow = e.Overflow || other.Overflow || len(ids) > 7
	e.Ended = ids[:min(7, len(ids))]
	if earlier(other.Registrar, e.Registrar) {
		proof := *other.Registrar
		e.Registrar = &proof
	}
	return e
}

func (e Evidence) valid() bool {
	if len(e.Ended) > 7 || e.Overflow && len(e.Ended) != 7 {
		return false
	}
	for i, id := range e.Ended {
		if !field(id) || i > 0 && id <= e.Ended[i-1] {
			return false
		}
	}
	if p := e.Registrar; p != nil && (!field(p.Origin) || !field(p.Permission) || p.Hi == 0 || p.At.Index == 0) {
		return false
	}
	b, err := json.Marshal(e)
	return err == nil && len(b) <= 6140
}

func (s Restrictions) Blocked(instance, generation string) bool {
	k := instance + "/" + generation
	_, ok := s.Cells[k]
	return ok || s.Retired[k]
}

func (s Restrictions) Watermark(r Restriction) uint64 { return s.Rows[r.key()].Hi }

func (s Restrictions) Restricted(instance, generation, permission string, after, enabled map[string]uint64) bool {
	if s.Blocked(instance, generation) {
		return true
	}
	for _, r := range s.Rows {
		if r.Instance != instance || r.Generation != generation {
			continue
		}
		if r.Effect == "purge" || r.Effect == "disable" && r.Hi > enabled[r.Origin] || r.Effect == "revoke" && r.Permission == permission && r.Hi > after[r.Origin] {
			return true
		}
	}
	return false
}

func (s *Restrictions) Hold(r Restriction) string {
	if !r.valid() {
		return CodeInvalid
	}
	if r.Effect == "isolate" {
		return s.MergeIsolation(r.Instance, r.Generation, Evidence{}, &r)
	}
	k := r.key()
	old, exists := s.Rows[k]
	if !exists && !s.roomFor(r) {
		return CodeFull
	}
	if old.Hi == r.Hi && old.End != r.End {
		old.End, r.End = true, true
		if old == r {
			s.Rows[k] = r
			return CodeOK
		}
	}
	if old.Hi == r.Hi && old != r {
		return CodeConflict
	}
	if old.Hi < r.Hi {
		if s.Rows == nil {
			s.Rows = make(map[string]Restriction)
		}
		s.Rows[k] = r
	}
	return CodeOK
}

func (s *Restrictions) Merge(other Restrictions) string {
	if !other.valid() {
		return CodeInvalid
	}
	next := s.Clone()
	if code := next.MergeRetired(other.Retired); code != CodeOK {
		return code
	}
	for _, r := range other.Rows {
		if code := next.Hold(r); code != CodeOK {
			return code
		}
	}
	for key, c := range other.Cells {
		if next.Retired[key] {
			continue
		}
		i, g, _ := strings.Cut(key, "/")
		if c.Registrar != nil {
			if code := next.MergeIsolation(i, g, c.Evidence, nil); code != CodeOK {
				return code
			}
		}
		for _, r := range c.Origins {
			if code := next.MergeIsolation(i, g, c.Evidence, &r); code != CodeOK {
				return code
			}
		}
	}
	*s = next
	return CodeOK
}

// A history comparison supplies a placeholder when only the origin is
// known. A real isolation at the same watermark refines that evidence.
func (r Restriction) historyOnly() bool {
	return r == (Restriction{Instance: r.Instance, Generation: r.Generation, Origin: r.Origin, Effect: "isolate", Hi: 1})
}

// MergeIsolation accepts one origin at a time, or a registrar proof alone.
func (s *Restrictions) MergeIsolation(instance, generation string, e Evidence, r *Restriction) string {
	if !field(instance) || !field(generation) || !e.valid() || r == nil && e.Registrar == nil {
		return CodeInvalid
	}
	k := instance + "/" + generation
	if s.Retired[k] {
		return CodeStaleGen
	}
	c, exists := s.Cells[k]
	joined := c.Join(e)
	var proofOrigin, recordOrigin string
	if joined.Registrar != nil {
		proofOrigin = joined.Registrar.Origin
	}
	if r != nil {
		recordOrigin = r.Origin
	}
	if !joined.valid() || !s.admitsOrigins(proofOrigin, recordOrigin) {
		return CodeFull
	}
	if !exists && len(s.Cells) >= MaxCells {
		return CodeFull
	}
	if r != nil {
		if !r.valid() || r.Effect != "isolate" || r.Instance != instance || r.Generation != generation {
			return CodeInvalid
		}
		old, found := c.Origins[r.Origin]
		if !found && len(c.Origins) >= MaxOrigins {
			return CodeFull
		}
		if old.Hi == r.Hi && old != *r && !old.historyOnly() && !r.historyOnly() {
			return CodeConflict
		}
		if old.Hi < r.Hi || old.historyOnly() {
			if c.Origins == nil {
				c.Origins = make(map[string]Restriction)
			}
			c.Origins[r.Origin] = *r
		}
	}
	c.Evidence = joined
	if s.Cells == nil {
		s.Cells = make(map[string]Isolation)
	}
	s.Cells[k] = c
	return CodeOK
}

func (s Restrictions) Clone() Restrictions {
	s.Rows = maps.Clone(s.Rows)
	s.Retired = maps.Clone(s.Retired)
	s.Cells = maps.Clone(s.Cells)
	for k, c := range s.Cells {
		c.Origins = maps.Clone(c.Origins)
		c.Evidence = Evidence{}.Join(c.Evidence)
		s.Cells[k] = c
	}
	return s
}

// MergeRetired preflights the entire union before discarding any cells.
// At most 2 MiB including the length prefixes and section counts.
func fitsTombstone(key string) bool {
	b, err := json.Marshal(key)
	return err == nil && len(b) <= 509
}

func (s *Restrictions) MergeRetired(other map[string]bool) string {
	if len(other) > MaxRetired {
		return CodeFull
	}
	count := len(s.Retired)
	for k, retired := range other {
		i, g, _ := strings.Cut(k, "/")
		if !retired || !field(i) || !field(g) || !fitsTombstone(k) {
			return CodeInvalid
		}
		if !s.Retired[k] {
			count++
		}
	}
	if count > MaxRetired {
		return CodeFull
	}
	if s.Retired == nil {
		s.Retired = make(map[string]bool)
	}
	for k := range other {
		s.Retired[k] = true
		delete(s.Cells, k)
	}
	return CodeOK
}

func (s Restrictions) valid() bool {
	if !s.admitsOrigins("", "") || len(s.Rows) > MaxRestrictions || len(s.Cells) > MaxCells || len(s.Retired) > MaxRetired {
		return false
	}
	for key, r := range s.Rows {
		if !r.valid() || key != r.key() || r.Effect == "isolate" {
			return false
		}
	}
	for key, retired := range s.Retired {
		i, g, _ := strings.Cut(key, "/")
		if !retired || !field(i) || !field(g) || !fitsTombstone(key) {
			return false
		}
	}
	for key, c := range s.Cells {
		i, g, _ := strings.Cut(key, "/")
		if !field(i) || !field(g) || s.Retired[key] || !c.valid() || len(c.Origins) > MaxOrigins || len(c.Origins) == 0 && c.Registrar == nil {
			return false
		}
		for o, r := range c.Origins {
			if !r.valid() || r.Effect != "isolate" || r.Origin != o || r.Instance != i || r.Generation != g {
				return false
			}
		}
	}
	return true
}

// Dominates checks every origin as well as the bounded history and proof.
func (c Isolation) Dominates(other Isolation) bool {
	joined := c.Join(other.Evidence)
	if joined.Overflow != c.Overflow || !slices.Equal(joined.Ended, c.Ended) || earlier(other.Registrar, c.Registrar) {
		return false
	}
	for id, want := range other.Origins {
		have := c.Origins[id]
		if have.Hi < want.Hi || have.Hi == want.Hi && have != want && !want.historyOnly() {
			return false
		}
	}
	return true
}

// Reserve the fallback slots independent of insertion and restore order.
func (s Restrictions) roomFor(r Restriction) bool {
	if !s.admitsOrigins(r.Origin, "") {
		return false
	}
	if len(s.Rows) >= MaxRestrictions {
		return false
	}
	if r.Effect == "revoke" || len(s.Rows) < MaxOrdinary {
		return true
	}
	count := 0
	for _, prior := range s.Rows {
		if prior.Effect != "revoke" {
			count++
		}
	}
	return count < MaxOrdinary
}

// Count identities across the entire retained image, including departed
// origins still named by registrar proofs. A known origin needs no new slot.
func (s Restrictions) admitsOrigins(first, second string) bool {
	if first == "" {
		first, second = second, ""
	}
	ids := map[string]struct{}{}
	for _, r := range s.Rows {
		if first == r.Origin && second == "" {
			return true
		}
		ids[r.Origin] = struct{}{}
		if len(ids) > MaxOrigins {
			return false
		}
	}
	for _, c := range s.Cells {
		if c.Registrar != nil {
			ids[c.Registrar.Origin] = struct{}{}
		}
		for origin := range c.Origins {
			ids[origin] = struct{}{}
		}
		if len(ids) > MaxOrigins {
			return false
		}
	}
	if first != "" {
		ids[first] = struct{}{}
	}
	if second != "" {
		ids[second] = struct{}{}
	}
	return len(ids) <= MaxOrigins
}

// The ordinary table is keyed by permission target. The cumulative log
// additionally distinguishes origins and retains fallback ends.
func NeedsEnd(r Restriction, sources ...Restrictions) bool {
	if r.End {
		return true
	}
	type target struct{ instance, generation, permission string }
	wanted := target{r.Instance, r.Generation, r.Permission}
	keys := map[target]bool{}
	for _, s := range sources {
		for _, old := range s.Rows {
			if old.Effect != "revoke" || old.End {
				continue
			}
			key := target{old.Instance, old.Generation, old.Permission}
			if key == wanted {
				return false
			}
			keys[key] = true
		}
	}
	return len(keys) >= MaxOrdinary
}

func (m *Machine) Ended(i, g string) bool {
	return slices.Contains(m.ended[i], g) || m.restrictions.Retired[i+"/"+g]
}

// Shadow the all-scope deletion until the replicated end has applied. Index
// zero is never a committed revision, so a widening CAS cannot use it.
func (m *Machine) Shadow(h Restrictions) {
	m.cellEnds(Revision{Epoch: m.Epoch}, m.restrictions, h)
	for _, r := range h.Rows {
		if !r.End || !m.ActiveGeneration(r.Instance, r.Generation) || m.restrictions.Watermark(r) >= r.Hi {
			continue
		}
		m.end(Revision{Epoch: m.Epoch}, Command{Instance: r.Instance, Key: GrantPrefix(r.Instance, r.Generation) + r.Permission + "/"})
	}
}

// A terminal permission proof outlives the ordinary table. Fence the first
// end even when no grant exists, then only advance for actual deletions.
func (m *Machine) cellEnds(rev Revision, before, incoming Restrictions) {
	for k, c := range incoming.Cells {
		i, g, _ := strings.Cut(k, "/")
		if !m.ActiveGeneration(i, g) {
			continue
		}
		m.endCell(rev, i, g, before.Cells[k], c)
	}
}
func (m *Machine) endCell(rev Revision, i, g string, old, c Isolation) {
	fenced := old.Registrar != nil
	for _, r := range old.Origins {
		fenced = fenced || r.PermissionHi != 0
	}
	end := func(permission string) {
		prefix := GrantPrefix(i, g) + permission + "/"
		if !fenced || len(m.List(prefix)) > 0 {
			m.end(rev, Command{Instance: i, Key: prefix})
			fenced = true
		}
	}
	if c.Registrar != nil && old.Registrar == nil {
		end(c.Registrar.Permission)
	}
	for id, r := range c.Origins {
		if r.PermissionHi != 0 && (old.Origins[id].Hi < r.Hi || old.Origins[id].historyOnly()) {
			end(r.Permission)
		}
	}
}
