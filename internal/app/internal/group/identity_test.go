package group

import (
	"encoding/binary"
	"testing"
	"time"

	pb "go.etcd.io/raft/v3/raftpb"
	"google.golang.org/protobuf/proto"

	"github.com/Bowl42/vandra/internal/app/internal/consensus"
)

// raftFrom is m as Node from sends it to b in b's epoch.
func raftFrom(t *testing.T, b *Node, m *pb.Message) []byte {
	t.Helper()
	body, err := proto.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	ep := b.Status().Epoch
	env := binary.BigEndian.AppendUint64(nil, ep.N)
	env = binary.BigEndian.AppendUint64(env, ep.Node)
	return envelope(kindRaft, append(env, body...))
}

func heartbeat(from, to, term uint64) *pb.Message {
	return &pb.Message{Type: pb.MsgHeartbeat.Enum(), From: new(from), To: new(to), Term: new(term)}
}

// A member speaks only for itself and as its role allows: a learner
// does not lead. A Node outside this member's configuration may be a
// leader added since, and is heard as one; raft's term decides.
func TestRaftOnlyAsTheSendersRoleAllows(t *testing.T) {
	n := threeMembers(t, true)
	b := n.nodes[nodeB]
	term := b.Status().Term
	b.Recv(laptop, raftFrom(t, b, heartbeat(laptop, nodeB, term+5)))
	b.Recv(witness, raftFrom(t, b, heartbeat(nodeA, nodeB, term+5)))
	if got := b.Status().Term; got != term {
		t.Fatalf("term moved to %d on a learner's or an impostor's heartbeat", got)
	}
	const added uint64 = 9
	b.Recv(added, raftFrom(t, b, heartbeat(added, nodeB, term+5)))
	if got := b.Status(); got.Term != term+5 || got.Leader != added {
		t.Fatalf("a leader outside the configuration it knows was not heard: %+v", got)
	}
}

// A membership change forwarded by another member is dropped: only the
// leader proposes one, after its kernel checked it. A Node that gossips
// its status is not made a member.
func TestNoMemberBypassesMembershipChecks(t *testing.T) {
	n := threeMembers(t, true)
	ld := n.leader()
	cc, err := proto.Marshal(&pb.ConfChangeV2{Changes: []*pb.ConfChangeSingle{{Type: pb.ConfChangeAddNode.Enum(), NodeId: new(uint64(9))}}})
	if err != nil {
		t.Fatal(err)
	}
	for _, from := range []uint64{laptop, others(n, ld.cfg.Self)[0]} {
		prop := &pb.Message{Type: pb.MsgProp.Enum(), From: new(from), To: new(ld.cfg.Self),
			Entries: []*pb.Entry{{Type: pb.EntryConfChangeV2.Enum(), Data: cc}}}
		ld.Recv(from, raftFrom(t, ld, prop))
	}
	n.add(10)
	if err := n.nodes[10].Join(ld.Status().Epoch, append(ld.Members(), consensus.Member{ID: 10, Role: consensus.Learner})); err != nil {
		t.Fatal(err)
	}
	n.run(5 * time.Second)
	for _, m := range n.leader().Members() {
		if m.ID == 9 || m.ID == 10 {
			t.Fatalf("%d became a member: %v", m.ID, n.leader().Members())
		}
	}
}
