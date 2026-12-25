package registrar

import (
	"crypto/sha256"
	"encoding/json"
	"slices"
	"strings"

	"github.com/openvandra/vandra/internal/app/internal/consensus"
)

const KindConfirm Kind = "confirm"

func (m *Machine) FoldRestrictions(h Restrictions) error {
	h = h.Clone()
	m.PruneEnded(&h)
	for k := range h.Retired {
		i, g, _ := strings.Cut(k, "/")
		// A tombstone dominates an inactive overflow, which it clears.
		if m.ActiveGeneration(i, g) {
			return ErrConflict
		}
	}
	old := m.restrictions
	code := m.restrictions.Merge(h)
	if code != CodeOK {
		return (Result{Code: code}).Err()
	}
	m.cellEnds(Revision{Epoch: m.Epoch, Index: m.Applied}, old, h)
	m.restrictions.limitOrdinary(old)
	for key, r := range m.restrictions.Rows {
		prior := old.Rows[key]
		if r.End && r.Hi > prior.Hi && m.ActiveGeneration(r.Instance, r.Generation) {
			m.end(Revision{Epoch: m.Epoch, Index: m.Applied}, Command{Instance: r.Instance, Key: GrantPrefix(r.Instance, r.Generation) + r.Permission + "/"})
		}
	}
	m.dirty.restrictions = true
	return nil
}

type Recovery struct {
	Invitations map[uint64]Invitation `json:",omitempty"`
	Anchors     []uint64              `json:",omitempty"`
	Recovering  bool
	Suspended   map[string]Revision
	Plan        [32]byte
}

type Confirmation struct {
	Epoch           consensus.Epoch
	Document        [32]byte
	Permanent       bool
	MissingResolved bool
	LossAccepted    bool
	Typed           string
	Expiry          int64
}

type GrantMode uint8

const (
	Denied GrantMode = iota
	NarrowOnly
	Allowed
)

func ordinary(permission string) bool {
	switch permission {
	case "api.read", "api.message", "api.control", "tools.provide", "commands.provide", "views.post", "prompts.open", "approvals.stop", "notices.policy", "notices.deliver", "events.read", "events.own", "secrets.write", "config.write", "config.detailed_errors", "calls.retry", "ops.ack", "families.define", "drain.write", "cleanup.call", "audit.append":
		return true
	}
	return false
}

func critical(permission string) bool {
	switch permission {
	case "content.write", "approvals.remember", "levels.raise", "approvals.allow_stale", "approvals.fail_open", "admission.vouch_stale", "admission.auto_admit", "api.manage", "transcripts.write", "exit.observe":
		return true
	}
	return false
}

type grantDetails struct {
	Permission string            `json:"permission"`
	Expires    int64             `json:"expires_ms"`
	After      map[string]uint64 `json:"after"`
}

func (m *Machine) Recover(epoch consensus.Epoch, plan [32]byte) error {
	if epoch.N <= m.Epoch.N || epoch.N == ^uint64(0) || epoch.Node == 0 {
		return ErrInvalid
	}
	m.Epoch = epoch
	m.Applied = max(1, m.Applied)
	// The new epoch counts its terms again and may reach the old one's, so
	// the calls the old one left running are made uncertain here.
	m.Reconcile(0)
	prior := m.recovery
	m.recovery = &Recovery{Recovering: true, Plan: plan, Suspended: map[string]Revision{}}
	if prior != nil {
		m.recovery.Invitations = prior.Invitations
		m.recovery.Anchors = prior.Anchors
	}
	for k, e := range m.entries {
		if !strings.HasPrefix(k, grantPrefix) {
			continue
		}
		var gr grantDetails
		if json.Unmarshal(e.Value, &gr) != nil || !ordinary(gr.Permission) {
			m.recovery.Suspended[k] = e.Rev
		}
	}
	m.dirty.meta = true
	m.dirty.restrictions = true
	return nil
}

func (m *Machine) Recovering() bool { return m.recovery != nil && m.recovery.Recovering }

// DocumentDigest excludes unrelated ledger churn, leader no-ops and the
// leader's term.
func (m *Machine) DocumentDigest() [32]byte {
	s := m.snapshot()
	s.Ledger = nil
	s.Clock = 0
	s.Applied = 0
	s.Term = 0
	b, _ := json.Marshal(s)
	return sha256.Sum256(b)
}

func (m *Machine) GrantMode(key string, rev Revision, enforcing bool) GrantMode {
	e, ok := m.entries[key]
	if !ok || e.Rev != rev || !strings.HasPrefix(key, grantPrefix) {
		return Denied
	}
	parts := strings.SplitN(strings.TrimPrefix(key, grantPrefix), "/", 4)
	var gr grantDetails
	if len(parts) != 4 || json.Unmarshal(e.Value, &gr) != nil || gr.Permission != parts[2] || m.active[parts[0]] != parts[1] || m.restrictions.Blocked(parts[0], parts[1]) {
		return Denied
	}
	if m.Restricted(Restrictions{}, parts[0], parts[1], gr.Permission, gr.After) {
		return Denied
	}
	if m.Recovering() || m.recovery != nil && m.recovery.Suspended[key] == rev {
		if enforcing && gr.Permission == "approvals.decide" {
			return NarrowOnly
		}
		return Denied
	}
	return Allowed
}

func (m *Machine) confirm(rev Revision, c Command) Result {
	var a Confirmation
	if m.recovery == nil || json.Unmarshal(c.Value, &a) != nil || !a.Permanent || a.Epoch != m.Epoch || a.Document != m.DocumentDigest() {
		return Result{Code: CodeConflict}
	}
	if m.Recovering() {
		if c.Key != "recovery" || !a.MissingResolved || !a.LossAccepted {
			return Result{Code: CodeInvalid}
		}
		m.recovery.Recovering = false
	} else {
		e, ok := m.entries[c.Key]
		var g grantDetails
		if !ok || c.IfRevision != e.Rev || m.recovery.Suspended[c.Key] != e.Rev || json.Unmarshal(e.Value, &g) != nil || !strings.HasPrefix(c.Key, GrantPrefix(c.Instance, c.Generation)+g.Permission+"/") {
			return Result{Code: CodeConflict}
		}
		if g.Expires != 0 && g.Expires <= m.ledger.clock || critical(g.Permission) && (a.Typed != c.Instance || g.Expires == 0 || a.Expiry != g.Expires) {
			return Result{Code: CodeInvalid}
		}
		delete(m.recovery.Suspended, c.Key)
		if m.GrantMode(c.Key, e.Rev, false) != Allowed {
			m.recovery.Suspended[c.Key] = e.Rev
			return Result{Code: CodeReserved}
		}
	}
	m.dirty.restrictions = true
	return Result{Code: CodeOK, Revision: rev}
}

// Disable coverage belongs to the applied instance, independent of grant coverage.
func (m *Machine) Restricted(held Restrictions, i, g, p string, after map[string]uint64) bool {
	var instance struct {
		Disabled bool
		Enabled  map[string]uint64 `json:"enabled_after"`
	}
	if m.active[i] != g || json.Unmarshal(m.entries[InstancePrefix+i].Value, &instance) != nil || instance.Disabled {
		return true
	}
	return held.Restricted(i, g, p, after, instance.Enabled) || m.restrictions.Restricted(i, g, p, after, instance.Enabled)
}

func (m *Machine) DisableCoverage(i, g string) map[string]uint64 {
	var coverage map[string]uint64
	for _, r := range m.restrictions.Rows {
		if r.Instance == i && r.Generation == g && r.Effect == "disable" {
			if coverage == nil {
				coverage = map[string]uint64{}
			}
			coverage[r.Origin] = r.Hi
		}
	}
	return coverage
}

func (m *Machine) RecoveryMatches(plan [32]byte) bool {
	return m.recovery != nil && m.recovery.Plan == plan
}

// Select targets after collecting every survivor so arrival order cannot
// choose which permissions require all-scope deletion.
func (s Restrictions) limitOrdinary(old Restrictions) {
	if len(s.Rows) <= MaxOrdinary {
		return
	}
	// Preserve the winner's ordinary slots. A sibling can only end a
	// reviewed grant with a strictly newer origin watermark.
	reserved := map[string]bool{}
	for _, r := range old.Rows {
		if r.Effect == "revoke" && !r.End {
			reserved[r.Instance+"/"+r.Generation+"/"+r.Permission] = true
		}
	}
	targets := map[string][]string{}
	var keys []string
	for key, r := range s.Rows {
		if r.Effect != "revoke" || r.End {
			continue
		}
		target := r.Instance + "/" + r.Generation + "/" + r.Permission
		if targets[target] == nil {
			keys = append(keys, target)
		}
		targets[target] = append(targets[target], key)
	}
	available := MaxOrdinary
	var incoming []string
	for _, target := range keys {
		if reserved[target] {
			available--
		} else {
			incoming = append(incoming, target)
		}
	}
	slices.Sort(incoming)
	for _, target := range incoming[min(len(incoming), max(0, available)):] {
		for _, key := range targets[target] {
			r := s.Rows[key]
			r.End = true
			s.Rows[key] = r
		}
	}
}
