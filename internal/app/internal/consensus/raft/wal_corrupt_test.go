package raft

import (
	"errors"
	"testing"

	etcdraft "go.etcd.io/raft/v3"
	pb "go.etcd.io/raft/v3/raftpb"

	"github.com/Bowl42/vandra/internal/app/internal/consensus"
)

// A record that fails its checksum before the last one is corruption:
// the log refuses to open rather than drop the hard states after it.
func TestCorruptionBeforeTheEndIsFatal(t *testing.T) {
	fs := newMemFS()
	fs.createDurable = true
	w := &wal{fs: fs}
	m := meta{epoch: consensus.Epoch{N: 1, Node: 1}, conf: &pb.ConfState{Voters: []uint64{1}},
		roles: map[uint64]consensus.Role{1: consensus.Voter}}
	if err := w.checkpoint(etcdraft.NewMemoryStorage(), m); err != nil {
		t.Fatal(err)
	}
	first := len(fs.files[walName(w.seq)].synced)
	for term := range uint64(2) {
		if err := w.write(frame(nil, recHard, mustMarshal(&pb.HardState{Term: new(term + 1), Vote: new(uint64(1))}))); err != nil {
			t.Fatal(err)
		}
	}
	// A byte of the first hard state, which a later one follows.
	fs.files[walName(w.seq)].synced[first+frameHead+1] ^= 0xff
	if _, _, err := openStore(fs); !errors.Is(err, errCorrupt) {
		t.Fatalf("a log corrupt before its end opened: %v", err)
	}
}

// A damaged first record with a write's recCommit after it is
// corruption too: the checkpoint was synced before that write began, so
// it is never taken for one a crash cut short, which would drop the file
// and the votes and commits it holds.
func TestADamagedFirstRecordIsFatal(t *testing.T) {
	fs := newMemFS()
	fs.createDurable = true
	w := &wal{fs: fs}
	m := meta{epoch: consensus.Epoch{N: 1, Node: 1}, conf: &pb.ConfState{Voters: []uint64{1}},
		roles: map[uint64]consensus.Role{1: consensus.Voter}}
	if err := w.checkpoint(etcdraft.NewMemoryStorage(), m); err != nil {
		t.Fatal(err)
	}
	if err := w.write(frame(nil, recHard, mustMarshal(&pb.HardState{Term: new(uint64(1)), Vote: new(uint64(1))}))); err != nil {
		t.Fatal(err)
	}
	fs.files[walName(w.seq)].synced[5] ^= 0xff
	if _, _, err := openStore(fs); !errors.Is(err, errCorrupt) {
		t.Fatalf("a log whose first record is damaged opened: %v", err)
	}
}

// A damaged checkpoint that no write follows, the only one ever synced,
// is corruption: dropping it would start the Node with no log at all.
func TestADamagedSoleCheckpointIsFatal(t *testing.T) {
	fs := newMemFS()
	fs.createDurable = true
	w := &wal{fs: fs}
	m := meta{epoch: consensus.Epoch{N: 1, Node: 1}, conf: &pb.ConfState{Voters: []uint64{1}},
		roles: map[uint64]consensus.Role{1: consensus.Voter}}
	if err := w.checkpoint(etcdraft.NewMemoryStorage(), m); err != nil {
		t.Fatal(err)
	}
	f := fs.files[walName(w.seq)].synced
	f[len(f)-1] ^= 0xff
	if _, _, err := openStore(fs); !errors.Is(err, errCorrupt) {
		t.Fatalf("a log whose sole checkpoint is damaged opened: %v", err)
	}
}
