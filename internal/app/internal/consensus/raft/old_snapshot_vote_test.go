package raft

import (
	"encoding/binary"
	"testing"

	pb "go.etcd.io/raft/v3/raftpb"
	"google.golang.org/protobuf/proto"

	"github.com/Bowl42/vandra/internal/app/internal/consensus"
)

// A joining Node that installs a snapshot naming it a learner, one of
// before it was made a voter arriving late among them, still grants no
// vote: only its own configuration making it a voter does.
func TestASnapshotNamingALearnerGivesNoVote(t *testing.T) {
	n, h := rejoinHost(t)
	members := []consensus.Member{{ID: 1, Role: consensus.Voter}, {ID: 2, Role: consensus.Learner}, {ID: 3, Role: consensus.Voter}}
	p := New(h, LAN)
	p.openFS = func(string) fsys { return h.fs }
	if err := p.Start(consensus.Start{Self: 2, Epoch: rejoinEpoch, Members: members, Force: true, Join: 7}); err != nil {
		t.Fatal(err)
	}
	ref := consensus.SnapshotRef{Epoch: rejoinEpoch, Index: 10, Term: 3, Members: members}
	p.Recv(1, envelope(t, &pb.Message{Type: pb.MsgSnap.Enum(), From: new(uint64(1)), To: new(uint64(2)), Term: new(uint64(3)),
		Snapshot: &pb.Snapshot{Data: consensus.MarshalRef(ref), Metadata: &pb.SnapshotMetadata{Index: new(uint64(10)), Term: new(uint64(3)),
			ConfState: &pb.ConfState{Voters: []uint64{1, 3}, Learners: []uint64{2}}}}}))
	if len(h.installed) != 1 {
		t.Fatalf("the snapshot was not installed: %v", h.installed)
	}
	// Past the leader's lease, a candidate whose log is as long asks.
	for range 2 * LAN.Election {
		p.Tick()
	}
	for _, typ := range []pb.MessageType{pb.MsgPreVote, pb.MsgVote} {
		n.queue = nil
		p.Recv(3, envelope(t, &pb.Message{Type: typ.Enum(), From: new(uint64(3)), To: new(uint64(2)), Term: new(uint64(4)),
			LogTerm: new(uint64(3)), Index: new(uint64(10))}))
		for _, s := range n.queue {
			m := &pb.Message{}
			if proto.Unmarshal(s.msg[16:], m) == nil && (m.GetType() == pb.MsgVoteResp || m.GetType() == pb.MsgPreVoteResp) && !m.GetReject() {
				t.Fatalf("a learner granted a %v", typ)
			}
		}
	}
}

func envelope(t *testing.T, m *pb.Message) []byte {
	b, err := proto.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return append(binary.BigEndian.AppendUint64(binary.BigEndian.AppendUint64(nil, rejoinEpoch.N), rejoinEpoch.Node), b...)
}
