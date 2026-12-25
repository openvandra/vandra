package group

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/openvandra/vandra/internal/app/internal/consensus"
	"github.com/openvandra/vandra/internal/app/internal/registrar"
)

const LocalCollection = "group-local"

type localState struct {
	conf        uint64
	provisional bool
	mu          sync.Mutex
	view        *registrar.Machine
	held        registrar.Restrictions
	version     uint64
	// uncertain is a write whose outcome is unknown: what is durable may
	// deny more than this copy does. Only a restart, which reads it again,
	// ends it.
	uncertain bool
	// pending is a denial known to be durable that held has no room for.
	pending *restrictionMessage
	cursor  int
	peer    int
	hold    narrowingHold
}

// closed reports whether local authorization is denied altogether.
func (l *localState) closed() bool { return l.uncertain || l.pending != nil }

// saveHeld runs a transaction that writes the held overlay or its pending
// denial. Every such write goes through it, with the local gate held: after
// one with an unknown outcome, this copy must not replace what is durable.
func (n *Node) saveHeld(fn func(registrar.Tx) error) error {
	l := &n.local
	if l.uncertain {
		return registrar.ErrUnavailable
	}
	err := n.cfg.Store.Update(context.Background(), fn)
	if err != nil {
		l.uncertain = true
	}
	return err
}

func (n *Node) publishApplied() {
	if n.cfg.LoadLocal == nil || n.m == nil {
		return
	}
	prepare := func(o *overlay) error {
		changed := n.m.PruneEnded(&o.held)
		// Freed room may admit the pending denial, saved in the same commit.
		if o.pending != nil {
			next := o.held.Clone()
			if next.MergeRetired(n.m.Restrictions().Retired) == registrar.CodeOK && o.pending.merge(&next) == registrar.CodeOK {
				o.held, o.cleared, changed = next, true, true
			}
		}
		if changed && o.encode(n.cfg.Network) != nil {
			o.cleared = false
		}
		o.view = n.m.AppliedView()
		o.view.Shadow(o.held)
		return nil
	}
	_ = n.replaceOverlay(prepare, n.publishView)
}

// publishView saves a changed overlay when it fits and may be saved, and
// publishes the view.
func (n *Node) publishView(o overlay) error {
	l := &n.local
	if o.rows != nil {
		err := n.saveHeld(func(tx registrar.Tx) error {
			if err := o.rows.put(tx); err != nil || !o.cleared {
				return err
			}
			return tx.Delete(LocalCollection, "pending")
		})
		if err == nil {
			l.held = o.held
			l.version++
			if o.cleared {
				l.pending = nil
			}
		}
	}
	l.view = o.view
	return nil
}

func (n *Node) restoreLocal(ctx context.Context) error {
	if n.cfg.LoadLocal == nil {
		return nil
	}
	rows, err := n.cfg.LoadLocal(ctx)
	if err != nil {
		return err
	}
	if b := rows["pending"]; b != nil {
		var pending restrictionMessage
		if len(b) > registrar.MaxEntry || json.Unmarshal(b, &pending) != nil {
			return registrar.ErrInvalid
		}
		n.local.pending = &pending
	}
	if b := rows["held"]; b != nil {
		var manifest heldManifest
		if json.Unmarshal(b, &manifest) != nil || manifest.Network != n.cfg.Network || manifest.Count < 1 || manifest.Count > 36 {
			return registrar.ErrInvalid
		}
		var body []byte
		for i := range manifest.Count {
			part := rows[fmt.Sprintf("held-%d", i)]
			if len(part) == 0 || len(part) > 256<<10 {
				return registrar.ErrInvalid
			}
			body = append(body, part...)
		}
		h, err := registrar.DecodeRestrictions(body)
		if sha256.Sum256(body) != manifest.Hash || err != nil || n.local.held.Merge(h) != registrar.CodeOK {
			return registrar.ErrInvalid
		}
	}
	n.publishApplied()
	return nil
}

type heldManifest struct {
	Network string
	Hash    [32]byte
	Count   int
}

func (n *Node) persistHeld(h registrar.Restrictions) error {
	rows, err := encodeHeld(n.cfg.Network, h)
	if err != nil {
		return err
	}
	if err = n.saveHeld(rows.put); err != nil {
		return err
	}
	n.local.held = h
	if n.local.view != nil {
		n.local.view.Shadow(h)
	}
	n.local.version++
	return nil
}

func (n *Node) AppliedEntry(key string) registrar.Entry {
	n.local.mu.Lock()
	defer n.local.mu.Unlock()
	if n.local.view == nil {
		return registrar.Entry{Key: key}
	}
	return n.local.view.Get(key)
}

func (n *Node) Take(r registrar.Restriction, rev registrar.Revision) (registrar.Restriction, error) {
	l := &n.local
	l.mu.Lock()
	defer l.mu.Unlock()
	n.admitNarrowing()
	if l.closed() || l.view == nil {
		return r, registrar.ErrUnavailable
	}
	if rev == (registrar.Revision{}) || l.view.Get(registrar.InstancePrefix+r.Instance).Revision != rev || !l.view.ActiveGeneration(r.Instance, r.Generation) {
		return r, registrar.ErrStaleInstance
	}
	h := l.held.Clone()
	applied := l.view.Restrictions()
	if r.Effect == "revoke" && (h.Blocked(r.Instance, r.Generation) || applied.Blocked(r.Instance, r.Generation)) {
		r.End = false
		r.Effect = "isolate"
		return r, nil
	}
	r.Hi = max(h.Watermark(r), applied.Watermark(r)) + 1
	if r.Hi == 0 {
		return r, registrar.ErrFull
	}
	if r.Effect == "revoke" {
		r.End = registrar.NeedsEnd(r, applied, h)
	}
	code := h.Hold(r)
	if code == registrar.CodeFull && r.Effect == "revoke" {
		r.End = false
		r.Effect = "isolate"
		r.PermissionHi = r.Hi
		r.Hi = 1
		code = h.Hold(r)
	}
	if code != registrar.CodeOK {
		if code == registrar.CodeFull {
			if err := n.deferRestriction(restrictionMessage{r.Instance, r.Generation, registrar.Delta{Record: &r}}); err != nil {
				return r, err
			}
		}
		return r, (registrar.Result{Code: code}).Err()
	}
	return r, n.persistHeld(h)
}

func (n *Node) Watermark(instance, generation, permission, origin string) uint64 {
	l := &n.local
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.view == nil || l.closed() {
		return 0
	}
	r := registrar.Restriction{Instance: instance, Generation: generation, Effect: "revoke", Permission: permission, Origin: origin}
	return max(l.held.Watermark(r), l.view.Restrictions().Watermark(r))
}

func (n *Node) Restricted(i, g, p string, after map[string]uint64) bool {
	l := &n.local
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.view == nil || l.provisional || l.closed() || l.view.Restricted(l.held, i, g, p, after)
}

func (n *Node) Policy(key string, grant, instance registrar.Revision, enforcing bool) registrar.GrantMode {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.fenced() {
		return registrar.Denied
	}
	l := &n.local
	l.mu.Lock()
	defer l.mu.Unlock()
	parts := strings.SplitN(key, "/", 5)
	if len(parts) != 5 || l.view == nil || l.provisional || l.closed() || l.view.Get(registrar.InstancePrefix+parts[1]).Revision != instance {
		return registrar.Denied
	}
	var g struct {
		After   map[string]uint64
		Expires int64 `json:"expires_ms"`
		MaxAge  int64 `json:"max_age_ms"`
	}
	if json.Unmarshal(l.view.Get(key).Value, &g) != nil || l.view.Restricted(l.held, parts[1], parts[2], parts[3], g.After) {
		return registrar.Denied
	}
	mode := l.view.GrantMode(key, grant, enforcing)
	if g.MaxAge != 0 {
		age, ok := n.stampAgeLocked()
		if !ok || age < 0 || age.Milliseconds() > g.MaxAge {
			return registrar.Denied
		}
	}
	if g.Expires != 0 && time.Now().UnixMilli() >= g.Expires {
		return registrar.Denied
	}
	return mode
}

func (n *Node) sendRestriction() {
	if n.cfg.Peers == nil || n.m == nil {
		return
	}
	l := &n.local
	l.mu.Lock()
	h := l.held
	l.mu.Unlock()
	type outbound struct {
		key   string
		delta registrar.Delta
	}
	var records []outbound
	committed := n.m.Restrictions()
	// Include applied-only evidence after a snapshot or a change of epoch.
	var heldStart int
	for _, source := range []registrar.Restrictions{committed, h} {
		heldStart = len(records)
		for _, k := range slices.Sorted(maps.Keys(source.Rows)) {
			r := source.Rows[k]
			records = append(records, outbound{r.Instance + "/" + r.Generation, registrar.Delta{Record: &r}})
		}
		for _, k := range slices.Sorted(maps.Keys(source.Cells)) {
			c := source.Cells[k]
			if h.Retired[k] || committed.Retired[k] {
				continue
			}
			if len(c.Origins) == 0 && c.Registrar != nil {
				records = append(records, outbound{k, registrar.Delta{Evidence: c.Evidence}})
			}
			for _, o := range slices.Sorted(maps.Keys(c.Origins)) {
				r := c.Origins[o]
				records = append(records, outbound{k, registrar.Delta{Record: &r, Evidence: c.Evidence}})
			}
		}
	}
	if len(records) == 0 {
		return
	}
	index := l.cursor % len(records)
	item := records[index]
	d := item.delta
	i, g, _ := strings.Cut(item.key, "/")
	l.cursor = (l.cursor + 1) % len(records)
	peers := n.cfg.Peers()
	if l.cursor == 0 && len(peers) > 0 {
		l.peer = (l.peer + 4) % len(peers)
	}
	b, err := json.Marshal(restrictionMessage{Instance: i, Generation: g, Delta: d})
	if err != nil || len(b) > registrar.MaxEntry {
		return
	}
	for offset := range min(4, len(peers)) {
		to := peers[(l.peer+offset)%len(peers)]
		if to != n.cfg.Self {
			n.cfg.Transport.Send(to, envelope(kindRestriction, b))
		}
	}
	r := d.Record
	if index < heldStart || n.repair.fence != nil || n.retired() || !n.ready() {
		return
	}
	if r == nil || r.Effect == "isolate" {
		if committed.Retired[item.key] || committed.Cells[item.key].Dominates(h.Cells[item.key]) {
			return
		}
	} else if committed.Watermark(*r) >= r.Hi || r.Effect == "revoke" && committed.Blocked(i, g) {
		return
	}
	value, err := json.Marshal(d)
	if err != nil {
		return
	}
	cmd := registrar.Command{Kind: registrar.KindRestrict, Instance: i, Generation: g, Key: registrar.InstancePrefix + i, Value: value}
	p := registrar.Proposal{Principal: n.principal(), Op: "restrict/" + cmd.Digest(), Command: cmd}
	p.At = time.Now().UnixMilli()
	if r != nil && r.At > 0 {
		p.At = r.At
	}
	entry := p.Encode()
	if len(entry) <= consensus.MaxEntrySize && len(cmd.Key)+len(value) <= registrar.MaxEntry {
		n.proposeRestriction(item.key, entry)
	}
}

type restrictionMessage struct {
	Instance, Generation string
	registrar.Delta
}

func (n *Node) receiveRestriction(from uint64, b []byte) {
	if n.cfg.Peers == nil || len(b) > registrar.MaxEntry || !slices.Contains(n.cfg.Peers(), from) {
		return
	}
	var d restrictionMessage
	if json.Unmarshal(b, &d) != nil || d.Record != nil && (d.Record.Instance != d.Instance || d.Record.Generation != d.Generation) {
		return
	}
	r := d.Record
	l := &n.local
	l.mu.Lock()
	defer l.mu.Unlock()
	if !d.Valid(d.Instance, d.Generation) || !n.validOrigins(from, d) || l.closed() || l.view != nil && l.view.Stale(d.Instance, d.Generation, d.Delta) {
		return
	}
	h := l.held.Clone()
	code := d.merge(&h)
	if code == registrar.CodeFull {
		_ = n.deferRestriction(d)
		return
	}
	if code != registrar.CodeOK {
		return
	}
	key := d.Instance + "/" + d.Generation
	switch {
	case d.Retired:
		if l.held.Retired[key] {
			return
		}
	case r == nil || r.Effect == "isolate":
		if l.held.Cells[key].Dominates(h.Cells[key]) {
			return
		}
	default:
		if l.held.Watermark(*r) >= r.Hi {
			return
		}
	}
	_ = n.persistHeld(h)
}

func (d restrictionMessage) merge(h *registrar.Restrictions) string {
	key := d.Instance + "/" + d.Generation
	if h.Retired[key] && (d.Record == nil || d.Record.Effect != "purge") {
		return registrar.CodeOK
	}
	if d.Retired {
		if d.Record != nil {
			return registrar.CodeInvalid
		}
		return h.MergeRetired(map[string]bool{key: true})
	}
	if d.Record == nil || d.Record.Effect == "isolate" {
		return h.MergeIsolation(d.Instance, d.Generation, d.Evidence, d.Record)
	}
	return h.Hold(*d.Record)
}

// A full overlay admits one pending denial and closes authorization. Further
// requests must retry at their source until replicated retirement frees room.
func (n *Node) deferRestriction(d restrictionMessage) error {
	l := &n.local
	l.version++
	b, err := json.Marshal(d)
	if err != nil || len(b) > registrar.MaxEntry {
		l.uncertain = true
		return registrar.ErrInvalid
	}
	err = n.saveHeld(func(tx registrar.Tx) error { return tx.Put(LocalCollection, "pending", b) })
	if err == nil {
		l.pending = &d
	}
	return err
}

func (n *Node) DisableCoverage(i, g string, revision registrar.Revision) (map[string]uint64, error) {
	l := &n.local
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.view == nil || l.provisional || l.closed() || l.view.Get(registrar.InstancePrefix+i).Revision != revision {
		return nil, registrar.ErrUnavailable
	}
	coverage := l.view.DisableCoverage(i, g)
	if l.held.Restricted(i, g, "", nil, coverage) || l.view.Restrictions().Restricted(i, g, "", nil, coverage) {
		return nil, registrar.ErrUnavailable
	}
	return coverage, nil
}

func (n *Node) Origin() string { return fmt.Sprintf("%x", n.cfg.Self) }

// Forwarders must be authenticated group members and name a known origin.
func (n *Node) validOrigins(from uint64, d restrictionMessage) bool {
	if n.m == nil {
		return false
	}
	member := slices.ContainsFunc(n.cons.Members(), func(m consensus.Member) bool { return m.ID == from })
	known := func(origin string) bool {
		if origin == fmt.Sprintf("%x", from) {
			return true
		}
		return member && (origin == n.Origin() || slices.ContainsFunc(n.cfg.Peers(), func(id uint64) bool { return id != 0 && origin == fmt.Sprintf("%x", id) }))
	}
	return (d.Record == nil || known(d.Record.Origin)) && (d.Evidence.Registrar == nil || member && known(d.Evidence.Registrar.Origin))
}

// Called by the leader under Node.mu. A new ready term has already
// applied its own entry, so every older proposal is settled or displaced.
func (n *Node) proposeRestriction(key string, entry []byte) {
	if n.inflightRestrictions == nil {
		n.inflightRestrictions = make(map[string]consensus.Proposed)
	}
	for cell, p := range n.inflightRestrictions {
		if p.Term != n.readyTerm || p.Index <= n.m.Applied {
			delete(n.inflightRestrictions, cell)
		}
	}
	if _, busy := n.inflightRestrictions[key]; busy || len(n.inflightRestrictions) >= 4 {
		return
	}
	p, err := n.cons.Propose(entry)
	if err == nil && p.Index > n.m.Applied {
		n.inflightRestrictions[key] = p
	}
}
