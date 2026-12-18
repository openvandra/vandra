package raft

import (
	pb "go.etcd.io/raft/v3/raftpb"

	"github.com/Bowl42/vandra/internal/app/internal/consensus"
)

// matches reports whether a snapshot's ref names the state raft's own
// metadata says it is: its index, term and configuration. Otherwise raft
// and the kernel would install different states.
func matches(ref consensus.SnapshotRef, md *pb.SnapshotMetadata) bool {
	if ref.Index != md.GetIndex() || ref.Term != md.GetTerm() {
		return false
	}
	cs := md.GetConfState()
	if len(cs.GetVotersOutgoing()) > 0 || len(cs.GetLearnersNext()) > 0 {
		return false
	}
	want := map[uint64]bool{}
	for _, id := range cs.GetVoters() {
		want[id] = true
	}
	for _, id := range cs.GetLearners() {
		want[id] = false
	}
	if len(want) != len(ref.Members) {
		return false
	}
	for _, m := range ref.Members {
		votes, ok := want[m.ID]
		if !ok || votes != m.Role.Votes() {
			return false
		}
		delete(want, m.ID)
	}
	return true
}
