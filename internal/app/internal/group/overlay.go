package group

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"sync"

	"github.com/openvandra/vandra/internal/app/internal/registrar"
)

// optimisticAttempts bounds the preparations a replacement may lose to
// concurrent narrowing before it holds narrowing back.
const optimisticAttempts = 4

// overlay is a replacement for the held overlay, derived without the local
// gate from the version it read. Held state is copy-on-write, so the copy
// stays consistent while authenticated narrowing proceeds.
type overlay struct {
	version uint64
	held    registrar.Restrictions
	// rows are the encoded held overlay, nil when it is not to be saved.
	rows    heldRows
	view    *registrar.Machine
	pending *restrictionMessage
	// cleared is set when held admits pending, which the commit then drops.
	cleared bool
}

func (n *Node) baseOverlay() overlay {
	l := &n.local
	l.mu.Lock()
	o := overlay{version: l.version, held: l.held, pending: l.pending}
	l.mu.Unlock()
	o.held = o.held.Clone()
	return o
}

func (o *overlay) encode(network string) error {
	rows, err := encodeHeld(network, o.held)
	o.rows = rows
	return err
}

// heldRows are the chunks of an encoded held overlay and the manifest that
// names their hash, built before any transaction takes them.
type heldRows map[string][]byte

func encodeHeld(network string, h registrar.Restrictions) (heldRows, error) {
	b := h.Encode()
	if len(b) > 9<<20 {
		return nil, registrar.ErrFull
	}
	m := heldManifest{Network: network, Hash: sha256.Sum256(b)}
	rows := heldRows{}
	for len(b) > 0 {
		part := b[:min(256<<10, len(b))]
		rows[fmt.Sprintf("held-%d", m.Count)] = part
		b = b[len(part):]
		m.Count++
	}
	meta, err := json.Marshal(m)
	if err != nil {
		return nil, err
	}
	rows["held"] = meta
	return rows, nil
}

func (r heldRows) put(tx registrar.Tx) error {
	for key, b := range r {
		if err := tx.Put(LocalCollection, key, b); err != nil {
			return err
		}
	}
	return nil
}

// replaceOverlay runs prepare, the fold, encoding and shadowing, off the
// local gate, and commit under it only while no local change has landed
// since. Callers hold n.mu, so only narrowing can change the held overlay
// meanwhile. After optimisticAttempts lost preparations, narrowing waits,
// without the gate that reads keep using, for one last preparation and its
// commit; a sustained stream of narrowing cannot starve the replacement.
func (n *Node) replaceOverlay(prepare func(*overlay) error, commit func(overlay) error) error {
	l := &n.local
	for attempt := 0; ; attempt++ {
		if attempt == optimisticAttempts {
			n.holdNarrowing()
			defer n.releaseNarrowing()
		}
		o := n.baseOverlay()
		if err := prepare(&o); err != nil {
			return err
		}
		l.mu.Lock()
		if l.version == o.version {
			err := commit(o)
			l.mu.Unlock()
			return err
		}
		l.mu.Unlock()
	}
}

type narrowingHold struct {
	count  int
	resume *sync.Cond
}

func (n *Node) holdNarrowing() {
	l := &n.local
	l.mu.Lock()
	l.hold.count++
	l.mu.Unlock()
}

func (n *Node) releaseNarrowing() {
	l := &n.local
	l.mu.Lock()
	l.hold.count--
	if l.hold.resume != nil {
		l.hold.resume.Broadcast()
	}
	l.mu.Unlock()
}

// admitNarrowing waits, with the local gate held, while a replacement holds
// narrowing back. Waiting releases the gate.
func (n *Node) admitNarrowing() {
	l := &n.local
	for l.hold.count > 0 {
		if l.hold.resume == nil {
			l.hold.resume = sync.NewCond(&l.mu)
		}
		l.hold.resume.Wait()
	}
}
