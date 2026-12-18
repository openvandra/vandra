package group

import (
	"encoding/binary"
	"testing"

	pb "go.etcd.io/raft/v3/raftpb"
	"google.golang.org/protobuf/proto"
)

// Raft from a Node that is not a member, or from a member speaking for
// another, moves nothing; the same message from its own sender does.
func TestRaftOnlyFromMembersForThemselves(t *testing.T) {
	n := threeMembers(t, false)
	n.add(laptop)
	b := n.nodes[nodeB]
	ep := b.Status().Epoch
	heartbeat := func(from uint64, term uint64) []byte {
		m, err := proto.Marshal(&pb.Message{Type: pb.MsgHeartbeat.Enum(), From: new(from), To: new(uint64(nodeB)), Term: new(term)})
		if err != nil {
			t.Fatal(err)
		}
		env := binary.BigEndian.AppendUint64(nil, ep.N)
		env = binary.BigEndian.AppendUint64(env, ep.Node)
		return envelope(kindRaft, append(env, m...))
	}
	term := b.Status().Term
	b.Recv(laptop, heartbeat(laptop, term+5))
	b.Recv(witness, heartbeat(nodeA, term+5))
	if got := b.Status().Term; got != term {
		t.Fatalf("term moved to %d on a message from a non-member or an impostor", got)
	}
	b.Recv(nodeA, heartbeat(nodeA, term+5))
	if got := b.Status().Term; got != term+5 {
		t.Fatalf("a member's own message left the term at %d", got)
	}
}
