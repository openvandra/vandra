package drill

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/Bowl42/vandra/internal/app/internal/consensus"
)

// ErrMajorityReachable refuses a recovery while the group can still elect.
var ErrMajorityReachable = errors.New("drill: a majority of voters is reachable")

// Recovery is what a forced recovery decided.
type Recovery struct {
	Epoch consensus.Epoch
	// From is the Node whose applied state was chosen, and its index.
	From    uint64
	Applied uint64
	// Unknown lists entries held beyond any applied index: never
	// replayed, shown to a person.
	Unknown []string
	// Kept lists restrictions found only in a plugin's tail.
	Kept []string
}

// Recover starts a new epoch from the highest applied state among the
// reachable Nodes, with the union of their restrictions, and installs it
// on every one of them. A retry with the same op returns the same epoch.
func (n *Node) Recover(op string, force bool) (Recovery, error) {
	if r, ok := n.recovered[op]; ok {
		return r, nil
	}
	reach := append([]*Node{n}, n.net.Reachable(n.ID)...)
	if majority(n.cons.Members(), reach) && !force {
		return Recovery{}, ErrMajorityReachable
	}
	best := reach[0]
	maxN := uint64(0)
	for _, p := range reach {
		maxN = max(maxN, p.doc.Epoch.N)
		if best.doc.Epoch.Less(p.doc.Epoch) || (best.doc.Epoch == p.doc.Epoch && p.doc.Applied > best.doc.Applied) {
			best = p
		}
	}
	rec := Recovery{Epoch: consensus.Epoch{N: maxN + 1, Node: n.ID}, From: best.ID, Applied: best.doc.Applied}
	doc := best.doc.clone()
	doc.Epoch, doc.Recovering = rec.Epoch, true
	for k, g := range doc.Grants {
		if g.suspendable() {
			doc.Suspended[k] = true
		}
	}
	keep := func(r Restriction) {
		if r.Hi > doc.Records[r.Key()].Hi {
			doc.Records[r.Key()] = r
		}
	}
	for _, p := range reach {
		for _, r := range p.store {
			keep(r)
		}
		for _, r := range p.doc.Records {
			keep(r)
		}
		for _, e := range p.tail() {
			c, ok := decodeCommand(e.Data)
			switch {
			case ok && c.Kind == KindRestrict && c.Restriction != nil:
				if c.Restriction.Hi > doc.Records[c.Restriction.Key()].Hi {
					rec.Kept = append(rec.Kept, c.Restriction.Key())
				}
				keep(*c.Restriction)
			case e.Index > rec.Applied:
				rec.Unknown = append(rec.Unknown, fmt.Sprintf("%d:%s", e.Index, c.Op))
			}
		}
	}
	// Recorded before the configuration is installed, so a retry never
	// raises the epoch twice.
	n.recovered[op] = rec
	var members []consensus.Member
	for _, p := range reach {
		role := p.Role()
		if role == 0 {
			role = consensus.Learner
		}
		members = append(members, consensus.Member{ID: p.ID, Role: role})
	}
	for _, p := range reach {
		if err := p.reform(doc.clone(), members); err != nil {
			return rec, err
		}
	}
	return rec, nil
}

// tail pages through what the plugin holds beyond the applied index.
func (n *Node) tail() []consensus.Entry {
	var out []consensus.Entry
	from := n.doc.Applied
	for {
		ents, next := n.cons.Tail(from, 64)
		out = append(out, ents...)
		if next == 0 {
			return out
		}
		from = next
	}
}

// reform makes doc this Node's document and starts the plugin on it,
// forced, with exactly members.
func (n *Node) reform(doc *Doc, members []consensus.Member) error {
	n.cons.Stop()
	n.volatile()
	n.doc = doc
	ref := n.snapshot()
	n.lastSnap = doc.Applied
	n.remember()
	return n.cons.Start(consensus.Start{Epoch: doc.Epoch, Self: n.ID, Members: members, Snapshot: ref, Force: true})
}

func majority(members []consensus.Member, reach []*Node) bool {
	voters, up := 0, 0
	for _, m := range members {
		if !m.Role.Votes() {
			continue
		}
		voters++
		if slices.ContainsFunc(reach, func(p *Node) bool { return p.ID == m.ID }) {
			up++
		}
	}
	return 2*up > voters
}

// adopt replaces this Node's document with a higher epoch's: it drops
// the losing branch (listing what it held, restrictions excepted), keeps
// its own restriction store, and joins the new configuration from an
// empty log so the leader sends it the epoch's snapshot.
func (n *Node) adopt(p *Node) {
	n.Discarded = nil
	for _, op := range n.doc.OpOrder {
		if _, ok := p.doc.Ops[op]; !ok && !strings.HasPrefix(op, "restrict/") {
			n.Discarded = append(n.Discarded, op)
		}
	}
	n.cons.Stop()
	n.volatile()
	n.doc = newDoc(p.doc.Epoch)
	n.lastSnap = 0
	_ = n.cons.Start(consensus.Start{Epoch: p.doc.Epoch, Self: n.ID, Members: p.cons.Members(), Force: true})
}

// gossipStatus compares (epoch, applied, hash) with every reachable
// peer: a higher epoch is adopted, a different hash at the same index
// stops widening on both, and a ready leader adds a Node of its epoch it
// does not know as a learner.
func (n *Node) gossipStatus() {
	if _, ok := n.hashes[n.doc.Applied]; !ok {
		n.remember()
	}
	for _, p := range n.net.Reachable(n.ID) {
		if n.doc.Epoch.Less(p.doc.Epoch) {
			n.adopt(p)
			return
		}
		if n.doc.Epoch != p.doc.Epoch {
			continue
		}
		mine, ok1 := n.hashes[p.doc.Applied]
		theirs, ok2 := p.hashes[p.doc.Applied]
		if ok1 && ok2 && mine != theirs {
			n.Diverged, p.Diverged = true, true
		}
		if n.Ready() && !slices.ContainsFunc(n.cons.Members(), func(m consensus.Member) bool { return m.ID == p.ID }) {
			_ = n.cons.Change(consensus.Change{Node: p.ID, Role: consensus.Learner})
		}
	}
}

// witnessHandOver moves leadership from a witness to a Node voter once
// that voter has caught up: a witness leads only to keep the group going.
func (n *Node) witnessHandOver() {
	if n.Role() != consensus.Witness || !n.Ready() {
		return
	}
	prog := n.cons.Progress()
	for _, m := range n.cons.Members() {
		if m.Role == consensus.Voter && prog[m.ID] >= n.doc.Applied && n.peer(m.ID) != nil {
			_ = n.cons.Transfer(m.ID)
			return
		}
	}
}

// Confirm ends recovering, as a person's review does.
func (n *Node) Confirm(op string) (*Pending, error) {
	return n.Write(Command{Op: op, Kind: KindConfirm})
}

// ConfirmGrant applies one suspended grant again.
func (n *Node) ConfirmGrant(op, target, perm string) (*Pending, error) {
	return n.Write(Command{Op: op, Kind: KindAllow, Key: grantKey(target, perm)})
}
