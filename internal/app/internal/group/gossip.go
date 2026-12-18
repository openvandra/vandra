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
}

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
}

// gossip sends this Node's status to every other member. A Node still
// joining says only that it is there, so the leader may count it
// reachable.
func (n *Node) gossip() {
	if n.m == nil && n.join != nil {
		n.sendStatus(status{Epoch: n.join.Epoch})
	}
	if n.m == nil {
		return
	}
	n.sendStatus(status{Epoch: n.m.Epoch, Applied: n.m.Applied, Hashes: n.hashes})
}

func (n *Node) sendStatus(s status) {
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

// compare stops widening when a member of the same epoch holds another
// state at an index both hashed. A Node joins only by a membership
// change a person asked for, never by gossiping.
func (n *Node) compare(from uint64, s status) {
	if n.m == nil || s.Epoch != n.m.Epoch {
		return
	}
	for i, mine := range n.hashes {
		if theirs, ok := s.Hashes[i]; ok && theirs != mine {
			n.diverged = true
		}
	}
}
