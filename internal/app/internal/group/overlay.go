package group

import (
	"sync"

	"github.com/Bowl42/vandra/internal/app/internal/registrar"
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
	// body is the encoded held overlay, nil when it is not to be saved.
	body []byte
	view *registrar.Machine
}

func (n *Node) baseOverlay() overlay {
	l := &n.local
	l.mu.Lock()
	o := overlay{version: l.version, held: l.held}
	l.mu.Unlock()
	o.held = o.held.Clone()
	return o
}

func (o *overlay) encode() error {
	o.body = o.held.Encode()
	if len(o.body) > 9<<20 {
		o.body = nil
		return registrar.ErrFull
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
