package raft

import (
	"testing"

	etcdraft "go.etcd.io/raft/v3"
	pb "go.etcd.io/raft/v3/raftpb"

	"github.com/Bowl42/vandra/internal/app/internal/consensus"
)

// A write torn after some of its records restarts as if none of it had
// been written: a snapshot is never kept without the hard state that
// commits it, nor a configuration without its roles.
func TestATornWriteIsReplayedWholeOrNotAtAll(t *testing.T) {
	snap := &pb.Snapshot{Metadata: &pb.SnapshotMetadata{Index: new(uint64(10)), Term: new(uint64(2)),
		ConfState: &pb.ConfState{Voters: []uint64{1}}}}
	two := meta{epoch: consensus.Epoch{N: 1, Node: 1}, conf: &pb.ConfState{Voters: []uint64{1, 2}}, confIndex: 5,
		roles: map[uint64]consensus.Role{1: consensus.Voter, 2: consensus.Voter}}
	for name, recs := range map[string][]rec{
		"snapshot, then its hard state": {{recSnap, mustMarshal(snap)},
			{recHard, mustMarshal(&pb.HardState{Term: new(uint64(2)), Commit: new(uint64(10))})}},
		"configuration, then its roles": {{recConf, encodeConf(two)}, {recMeta, encodeMeta(two)}},
	} {
		fs := newMemFS()
		fs.createDurable = true
		w := &wal{fs: fs}
		one := meta{epoch: consensus.Epoch{N: 1, Node: 1}, conf: &pb.ConfState{Voters: []uint64{1}},
			roles: map[uint64]consensus.Role{1: consensus.Voter}}
		if err := w.checkpoint(etcdraft.NewMemoryStorage(), one); err != nil {
			t.Fatal(err)
		}
		// The second record loses its last byte.
		write := appendWrite(nil, w.salt, w.next, recs)
		if _, err := w.f.Write(write[:len(write)-1]); err != nil {
			t.Fatal(err)
		}
		if err := w.f.Sync(); err != nil {
			t.Fatal(err)
		}
		st, ok, err := openStore(fs)
		if err != nil || !ok {
			t.Fatalf("%s: reopen: %v %v", name, ok, err)
		}
		s, _ := st.Snapshot()
		hs, cs, _ := st.InitialState()
		if s.GetMetadata().GetIndex() > hs.GetCommit() {
			t.Fatalf("%s: snapshot at %d kept with commit %d", name, s.GetMetadata().GetIndex(), hs.GetCommit())
		}
		for _, id := range append(cs.GetVoters(), cs.GetLearners()...) {
			if _, ok := st.roles[id]; !ok {
				t.Fatalf("%s: member %d of the configuration (index %d) has no role", name, id, st.confIndex)
			}
		}
	}
}
