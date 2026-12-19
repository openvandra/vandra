package raft

import (
	"errors"
	"fmt"
	"testing"

	pb "go.etcd.io/raft/v3/raftpb"
	"google.golang.org/protobuf/proto"

	"github.com/Bowl42/vandra/internal/app/internal/consensus"
)

// pair is two voters whose messages a test delivers.
type pair struct {
	t     *testing.T
	ps    map[uint64]*Plugin
	queue []sent
	// drop says which messages are lost.
	drop func(*pb.Message) bool
	// answered counts the reads answered on each member.
	answered map[uint64]int
}

type sent struct {
	from, to uint64
	msg      []byte
}

type pairHost struct {
	kernel
	n  *pair
	id uint64
}

func (h *pairHost) Send(to uint64, msg []byte) {
	h.n.queue = append(h.n.queue, sent{h.id, to, msg})
}
func (h *pairHost) ReadIndex([]byte, uint64)    { h.n.answered[h.id]++ }
func (h *pairHost) Committed([]consensus.Entry) {}

func newPair(t *testing.T) *pair {
	n := &pair{t: t, ps: map[uint64]*Plugin{}, drop: func(*pb.Message) bool { return false }, answered: map[uint64]int{}}
	members := []consensus.Member{{ID: 1, Role: consensus.Voter}, {ID: 2, Role: consensus.Voter}}
	for _, id := range []uint64{1, 2} {
		h := &pairHost{kernel: kernel{t: t, fs: newMemFS()}, n: n, id: id}
		p := New(h, LAN)
		p.openFS = func(string) fsys { return h.fs }
		if err := p.Start(consensus.Start{Self: id, Epoch: consensus.Epoch{N: 1, Node: 1}, Members: members, Force: true}); err != nil {
			t.Fatal(err)
		}
		n.ps[id] = p
	}
	return n
}

func (n *pair) deliver() {
	for len(n.queue) > 0 {
		s := n.queue[0]
		n.queue = n.queue[1:]
		m := &pb.Message{}
		if proto.Unmarshal(s.msg[16:], m) != nil {
			n.t.Fatal("malformed message")
		}
		if !n.drop(m) {
			n.ps[s.to].Recv(s.from, s.msg)
		}
	}
}

// A leader whose heartbeat answers are lost while appends flow holds no
// more than maxReads unanswered reads, its own and those forwarded, and
// takes reads again once they are answered.
func TestALeaderHoldsBoundedReads(t *testing.T) {
	n := newPair(t)
	var ld, fl *Plugin
	for range 200 {
		n.ps[1].Tick()
		n.deliver()
		if n.ps[1].Status().Leads {
			ld, fl = n.ps[1], n.ps[2]
			break
		}
	}
	if ld == nil {
		t.Fatal("no leader")
	}
	if _, err := ld.Propose([]byte("e")); err != nil {
		t.Fatal(err)
	}
	n.deliver()
	n.drop = func(m *pb.Message) bool { return m.GetType() == pb.MsgHeartbeatResp }
	for i := range maxReads {
		if err := fl.ReadIndex(fmt.Appendf(nil, "f%d", i)); err != nil {
			t.Fatal(err)
		}
		n.deliver()
	}
	if err := ld.ReadIndex([]byte("l")); !errors.Is(err, consensus.ErrBusy) {
		t.Fatalf("a leader holding %d unanswered reads took another: %v", maxReads, err)
	}
	n.drop = func(*pb.Message) bool { return false }
	ld.Tick()
	n.deliver()
	if n.answered[2] != maxReads {
		t.Fatalf("%d of the follower's reads answered", n.answered[2])
	}
	if err := ld.ReadIndex([]byte("l")); err != nil {
		t.Fatalf("a leader whose reads were answered refused one: %v", err)
	}
}
