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

	"github.com/Bowl42/vandra/internal/app/internal/registrar"
)

const LocalCollection = "group-local"

type localState struct {
	mu        sync.Mutex
	view      *registrar.Machine
	held      registrar.Restrictions
	version   uint64
	uncertain bool
	cursor    int
}

func (n *Node) publishApplied() {
	if n.cfg.LoadLocal == nil || n.m == nil {
		return
	}
	v := n.m.AppliedView()
	n.local.mu.Lock()
	n.local.view = v
	n.local.mu.Unlock()
}

func (n *Node) restoreLocal(ctx context.Context) error {
	if n.cfg.LoadLocal == nil {
		return nil
	}
	rows, err := n.cfg.LoadLocal(ctx)
	if err != nil {
		return err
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
		var h registrar.Restrictions
		if sha256.Sum256(body) != manifest.Hash || json.Unmarshal(body, &h) != nil || n.local.held.Merge(h) != registrar.CodeOK {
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

func putHeld(tx registrar.Tx, network string, b []byte) error {
	m := heldManifest{Network: network, Hash: sha256.Sum256(b)}
	for len(b) > 0 {
		part := b[:min(256<<10, len(b))]
		if err := tx.Put(LocalCollection, fmt.Sprintf("held-%d", m.Count), part); err != nil {
			return err
		}
		b = b[len(part):]
		m.Count++
	}
	meta, err := json.Marshal(m)
	if err != nil {
		return err
	}
	return tx.Put(LocalCollection, "held", meta)
}

func (n *Node) persistHeld(h registrar.Restrictions) error {
	b, err := json.Marshal(h)
	if err != nil || len(b) > 9<<20 {
		return registrar.ErrFull
	}
	err = n.cfg.Store.Update(context.Background(), func(tx registrar.Tx) error { return putHeld(tx, n.cfg.Network, b) })
	if err != nil {
		n.local.uncertain = true
		return err
	}
	n.local.held = h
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
	if l.uncertain || l.view == nil {
		return r, registrar.ErrUnavailable
	}
	if l.view.Get(registrar.InstancePrefix+r.Instance).Revision != rev {
		return r, registrar.ErrStaleInstance
	}
	h := l.held.Clone()
	r.Hi = max(h.Watermark(r), l.view.Restrictions().Watermark(r)) + 1
	if r.Hi == 0 {
		return r, registrar.ErrFull
	}
	code := h.Hold(r)
	if code == registrar.CodeFull && r.Effect == "revoke" {
		r.Effect = "isolate"
		r.PermissionHi = r.Hi
		r.Hi = 1
		code = h.Hold(r)
	}
	if code != registrar.CodeOK {
		return r, (registrar.Result{Code: code}).Err()
	}
	return r, n.persistHeld(h)
}

func (n *Node) Watermark(instance, generation, permission, origin string) uint64 {
	l := &n.local
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.view == nil || l.uncertain {
		return 0
	}
	r := registrar.Restriction{Instance: instance, Generation: generation, Effect: "revoke", Permission: permission, Origin: origin}
	return max(l.held.Watermark(r), l.view.Restrictions().Watermark(r))
}

func (n *Node) Restricted(i, g, p string, after map[string]uint64) bool {
	l := &n.local
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.view == nil || l.uncertain || l.held.Restricted(i, g, p, after) || l.view.Restrictions().Restricted(i, g, p, after)
}

func (n *Node) Policy(key string, grant, instance registrar.Revision, enforcing bool) registrar.GrantMode {
	l := &n.local
	l.mu.Lock()
	defer l.mu.Unlock()
	parts := strings.SplitN(key, "/", 5)
	if len(parts) != 5 || l.view == nil || l.uncertain || l.view.Get(registrar.InstancePrefix+parts[1]).Revision != instance {
		return registrar.Denied
	}
	var g struct{ After map[string]uint64 }
	if json.Unmarshal(l.view.Get(key).Value, &g) != nil || l.held.Restricted(parts[1], parts[2], parts[3], g.After) {
		return registrar.Denied
	}
	return l.view.GrantMode(key, grant, enforcing)
}

func (n *Node) sendRestriction() {
	if n.cfg.Peers == nil || n.m == nil {
		return
	}
	l := &n.local
	l.mu.Lock()
	h := l.held
	var records []registrar.Delta
	for _, k := range slices.Sorted(maps.Keys(h.Rows)) {
		r := h.Rows[k]
		records = append(records, registrar.Delta{Record: &r})
	}
	for _, k := range slices.Sorted(maps.Keys(h.Cells)) {
		c := h.Cells[k]
		for _, o := range slices.Sorted(maps.Keys(c.Origins)) {
			r := c.Origins[o]
			records = append(records, registrar.Delta{Record: &r, Evidence: c.Evidence})
		}
	}
	if len(records) == 0 {
		l.mu.Unlock()
		return
	}
	d := records[l.cursor%len(records)]
	l.cursor = (l.cursor + 1) % len(records)
	l.mu.Unlock()
	b, err := json.Marshal(d)
	if err != nil || len(b) > registrar.MaxEntry {
		return
	}
	for _, to := range n.cfg.Peers() {
		if to != n.cfg.Self {
			n.cfg.Transport.Send(to, envelope(kindRestriction, b))
		}
	}
	r := d.Record
	if !n.ready() {
		return
	}
	committed := n.m.Restrictions()
	if r.Effect == "isolate" {
		c := committed.Cells[r.Instance+"/"+r.Generation]
		if c.Origins[r.Origin].Hi >= r.Hi && c.Digest() == h.Cells[r.Instance+"/"+r.Generation].Digest() {
			return
		}
	} else if committed.Watermark(*r) >= r.Hi || committed.Blocked(r.Instance, r.Generation) {
		return
	}
	cmd := registrar.Command{Kind: registrar.KindRestrict, Instance: r.Instance, Generation: r.Generation, Key: registrar.InstancePrefix + r.Instance, Value: b}
	p := registrar.Proposal{Principal: n.principal(), Op: "restrict/" + cmd.Digest(), At: r.At, Command: cmd}
	_, _ = n.cons.Propose(p.Encode())
}

func (n *Node) receiveRestriction(from uint64, b []byte) {
	if n.cfg.Peers == nil || len(b) > registrar.MaxEntry || !slices.Contains(n.cfg.Peers(), from) {
		return
	}
	var d registrar.Delta
	if json.Unmarshal(b, &d) != nil || d.Record == nil {
		return
	}
	r := *d.Record
	l := &n.local
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.uncertain {
		return
	}
	h := l.held.Clone()
	if r.Effect == "isolate" {
		key := r.Instance + "/" + r.Generation
		if h.MergeIsolation(r.Instance, r.Generation, d.Evidence, &r) != registrar.CodeOK || h.Cells[key].Digest() == l.held.Cells[key].Digest() {
			return
		}
	} else if h.Watermark(r) >= r.Hi || h.Hold(r) != registrar.CodeOK {
		return
	}
	_ = n.persistHeld(h)
}
