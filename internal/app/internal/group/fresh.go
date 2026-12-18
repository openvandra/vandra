package group

import "time"

// Fresh reports whether this Node may widen from the document. Until
// freshness stamps exist only a group of one member, which is its own
// majority, is fresh; a Node whose state hash diverged never is.
func (n *Node) Fresh() bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.failed == nil && !n.diverged && n.m != nil && len(n.cons.Members()) == 1
}

// StampAge is how old this Node's freshness proof is; false if it holds
// none.
func (n *Node) StampAge() (time.Duration, bool) {
	if n.Fresh() {
		return 0, true
	}
	return 0, false
}
