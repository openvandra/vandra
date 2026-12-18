package group

import (
	"encoding/json"
	"maps"
	"slices"
	"time"

	"github.com/Bowl42/vandra/internal/app/internal/consensus"
)

// Kernel messages between members: the plugin's own, and the kernel's
// status each member gossips.
const (
	kindRaft byte = iota + 1
	kindStatus
	kindStampAsk
	kindStamp
)

// State hashes are taken every hashEvery applied indexes and the last
// keptHashes kept: two members are compared only within that window, so
// one that lags further is compared once it catches up.
const (
	hashEvery  = 64
	keptHashes = 16
	// heardWithin is how recently a member must have been heard from to
	// count as reachable for a membership change.
	heardWithin = 5 * time.Second
)

func envelope(kind byte, b []byte) []byte { return append([]byte{kind}, b...) }

// status is what a member gossips: its epoch, applied index and the
// state hashes it holds.
type status struct {
	Epoch   consensus.Epoch     `json:"epoch"`
	Applied uint64              `json:"applied"`
	Hashes  map[uint64][32]byte `json:"hashes"`
	// Witness says the Node runs as a witness.
	Witness bool `json:"witness,omitempty"`
	// Leader is the leader the Node follows, in Term, under the
	// configuration applied at Conf.
	Leader uint64 `json:"leader,omitempty"`
	Term   uint64 `json:"term,omitempty"`
	Conf   uint64 `json:"conf,omitempty"`
}

// said is the leader a member last said it follows, at term, under the
// configuration it had applied at conf.
type said struct{ leader, term, conf uint64 }

func (n *Node) recv(from uint64, msg []byte) {
	if len(msg) == 0 || n.failed != nil {
		return
	}
	n.heard[from] = n.cfg.Clock.Now()
	switch msg[0] {
	case kindRaft:
		// The plugin takes from each sender what its role allows.
		n.cons.Recv(from, msg[1:])
	case kindStatus:
		var s status
		if json.Unmarshal(msg[1:], &s) == nil {
			if s.Witness {
				n.witnesses[from] = true
			} else {
				delete(n.witnesses, from)
			}
			if s.Epoch == n.cons.Status().Epoch {
				n.leaders[from] = said{s.Leader, s.Term, s.Conf}
			}
			n.compare(from, s)
		}
	case kindStampAsk, kindStamp:
		var s stampMsg
		if json.Unmarshal(msg[1:], &s) != nil {
			return
		}
		if msg[0] == kindStampAsk {
			n.answerStamp(from, s)
		} else {
			n.gotStamp(from, s)
		}
	}
}

func (n *Node) remember() {
	n.hashes[n.m.Applied] = n.m.Hash()
	for len(n.hashes) > keptHashes {
		delete(n.hashes, slices.Min(slices.Collect(maps.Keys(n.hashes))))
	}
	n.hashesDirty = true
}

// gossip sends this Node's status to every other member. A Node that
// applied nothing since its last hash hashes where it stands, so members
// idle at the same index compare there. A Node still joining says only
// that it is there, so the leader may count it reachable.
func (n *Node) gossip() {
	if n.m == nil && n.join != nil {
		n.sendStatus(status{Epoch: n.join.Epoch})
	}
	if n.m == nil {
		return
	}
	if _, ok := n.hashes[n.m.Applied]; !ok {
		n.remember()
	}
	if err := n.saveHashes(); err != nil {
		n.fail(err)
		return
	}
	n.sendStatus(status{Epoch: n.m.Epoch, Applied: n.m.Applied, Hashes: n.hashes})
}

func (n *Node) sendStatus(s status) {
	s.Witness = n.cfg.Witness
	if st := n.cons.Status(); st.Leader != 0 {
		s.Leader, s.Term, s.Conf = st.Leader, st.Term, st.Conf
	}
	b, err := json.Marshal(s)
	if err != nil {
		return
	}
	for _, m := range n.cons.Members() {
		if m.ID != n.cfg.Self {
			n.cfg.Transport.Send(m.ID, envelope(kindStatus, b))
		}
	}
}

// compare stops widening, for good, when a member of the same epoch
// holds another state at an index both hashed; only a member's hashes
// count. A Node joins only by a membership change a person asked for,
// never by gossiping.
func (n *Node) compare(from uint64, s status) {
	if n.m == nil || s.Epoch != n.m.Epoch || n.diverged {
		return
	}
	if !slices.ContainsFunc(n.cons.Members(), func(m consensus.Member) bool { return m.ID == from }) {
		return
	}
	for i, mine := range n.hashes {
		if theirs, ok := s.Hashes[i]; ok && theirs != mine {
			n.diverged, n.hashesDirty = true, true
		}
	}
	if err := n.saveHashes(); err != nil {
		n.fail(err)
	}
}

// vouched reports whether a voter of the configuration, other than id,
// last said id leads at term or a later one; a learner's word counts for
// nothing, as its vote does. A word counts only under the configuration
// it was said in, as this Node has it, and lapses once its term passes
// the one said: a leader since removed is not heard on it while the
// member that said it sleeps, nor on a word said before the removal
// that arrives after it.
func (n *Node) vouched(id, term uint64) bool {
	st := n.cons.Status()
	for _, m := range n.cons.Members() {
		if s, ok := n.leaders[m.ID]; ok && m.ID != id && m.Role.Votes() && s.leader == id && s.term >= term && s.term >= st.Term && s.conf == st.Conf {
			return true
		}
	}
	return false
}
