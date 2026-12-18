package raft

import (
	pb "go.etcd.io/raft/v3/raftpb"

	"github.com/Bowl42/vandra/internal/app/internal/consensus"
)

// allowed reports whether m's sender may send it, by the role this
// member's configuration gives it.
func (p *Plugin) allowed(m *pb.Message) bool {
	role, member := p.st.roles[m.GetFrom()]
	switch t := m.GetType(); {
	case t == pb.MsgProp:
		// Forwarded proposals carry entries only: a membership change is
		// proposed by the leader itself, once its kernel checked it.
		for _, e := range m.GetEntries() {
			if e.GetType() != pb.EntryNormal {
				return false
			}
		}
		return member
	case !member:
		// A leader added after this member last heard of the
		// configuration, as one waking from sleep may not have: raft's
		// term decides whether it still leads. Nothing else is taken
		// from a Node outside the configuration.
		return t == pb.MsgApp || t == pb.MsgHeartbeat || t == pb.MsgSnap || t == pb.MsgReadIndexResp
	case role == consensus.Learner:
		// A learner neither votes nor leads.
		return t == pb.MsgAppResp || t == pb.MsgHeartbeatResp || t == pb.MsgReadIndex
	}
	return true
}
