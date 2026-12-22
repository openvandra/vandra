package group

import "github.com/Bowl42/vandra/internal/app/internal/registrar"

// overlay is a replacement for the held overlay, derived without the local
// gate from the version it read. Held state is copy-on-write, so the copy
// stays consistent while authenticated narrowing proceeds.
type overlay struct {
	version uint64
	held    registrar.Restrictions
	// body is the encoded held overlay, nil when fold left it unchanged.
	body []byte
}

// prepareOverlay runs fold, encoding and size checks off the local gate.
// Its result may be committed only while the local version is unchanged;
// otherwise the caller prepares again, so a narrowing that landed in
// between is never lost. Each retry follows a committed local change.
func (n *Node) prepareOverlay(fold func(*registrar.Restrictions) (bool, error)) (overlay, error) {
	l := &n.local
	l.mu.Lock()
	o := overlay{version: l.version, held: l.held}
	l.mu.Unlock()
	o.held = o.held.Clone()
	changed, err := fold(&o.held)
	if err != nil || !changed {
		return o, err
	}
	o.body = o.held.Encode()
	if len(o.body) > 9<<20 {
		return o, registrar.ErrFull
	}
	return o, nil
}

// current reports, with the local gate held, whether o is still based on
// the latest held overlay.
func (n *Node) current(o overlay) bool { return n.local.version == o.version }
