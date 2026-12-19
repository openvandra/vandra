package raft

import (
	"encoding/binary"
	"testing"

	pb "go.etcd.io/raft/v3/raftpb"
	"google.golang.org/protobuf/proto"

	"github.com/Bowl42/vandra/internal/app/internal/consensus"
)

// A Node that voted in a term and then joins the group again, under the
// same raft id, does not vote a second time in that term.
func TestARejoinedNodeDoesNotVoteTwiceInATerm(t *testing.T) {
	n := &pair{t: t, drop: func(*pb.Message) bool { return false }, answered: map[uint64]int{}, delivered: map[uint64]uint64{}}
	h := &pairHost{kernel: kernel{t: t, fs: newMemFS()}, n: n, id: 2}
	ep := consensus.Epoch{N: 1, Node: 1}
	members := []consensus.Member{{ID: 1, Role: consensus.Voter}, {ID: 2, Role: consensus.Voter}, {ID: 3, Role: consensus.Voter}}
	start := func(join uint64) *Plugin {
		p := New(h, LAN)
		p.openFS = func(string) fsys { return h.fs }
		if err := p.Start(consensus.Start{Self: 2, Epoch: ep, Members: members, Force: true, Join: join}); err != nil {
			t.Fatal(err)
		}
		return p
	}
	const term = 5
	// granted asks p for from's vote at term and reports whether it was
	// given.
	granted := func(p *Plugin, from uint64) bool {
		n.queue = nil
		body, err := proto.Marshal(&pb.Message{Type: pb.MsgVote.Enum(), From: new(from), To: new(uint64(2)), Term: new(uint64(term)),
			LogTerm: new(uint64(1)), Index: new(uint64(10))})
		if err != nil {
			t.Fatal(err)
		}
		p.Recv(from, append(binary.BigEndian.AppendUint64(binary.BigEndian.AppendUint64(nil, ep.N), ep.Node), body...))
		for _, s := range n.queue {
			m := &pb.Message{}
			if proto.Unmarshal(s.msg[16:], m) == nil && m.GetType() == pb.MsgVoteResp && m.GetTo() == from && !m.GetReject() {
				return true
			}
		}
		return false
	}
	p := start(0)
	if !granted(p, 1) {
		t.Fatal("no vote for the first candidate")
	}
	p.Stop()
	p = start(7)
	if granted(p, 3) {
		t.Fatalf("a rejoined Node voted twice at term %d", term)
	}
	if s := p.Status(); s.Term < term {
		t.Fatalf("a rejoined Node went back from term %d to %d", term, s.Term)
	}
}
