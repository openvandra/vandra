package raft

import (
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"maps"
	"slices"

	etcdraft "go.etcd.io/raft/v3"
	pb "go.etcd.io/raft/v3/raftpb"
	"google.golang.org/protobuf/proto"

	"github.com/Bowl42/vandra/internal/app/internal/consensus"
)

// The write-ahead log is a sequence of files, each starting with a
// checkpoint of the whole state (between recBegin and recEnd) followed by
// what was appended since. A new file is written at every compaction and
// the older ones removed once it is synced, so the log holds about what
// the last snapshot left. Every record is framed with its length and a
// CRC-32C; a crash can only tear the end of the last file, which opening
// truncates. Records depend on each other (a snapshot on the hard state
// that commits it, a configuration on the roles beside it), so each write
// ends with recCommit and replay takes a write whole or not at all.
const (
	walSuffix = ".wal"
	// tmpSuffix marks a checkpoint not yet synced whole.
	tmpSuffix = ".tmp"
	// maxRecord bounds a record: entries are batched up to it.
	maxRecord = 2 << 20
	frameHead = 9
)

type recType byte

const (
	recBegin recType = iota + 1
	recEnd
	// recMeta is the epoch and every member's role.
	recMeta
	// recConf is the configuration and the index it was applied at.
	recConf
	recSnap
	recHard
	recEntries
	// recCommit ends one write: what precedes it since the last one is
	// replayed together.
	recCommit
)

var crcTable = crc32.MakeTable(crc32.Castagnoli)

var errCorrupt = errors.New("raft: write-ahead log corrupt")

func frame(b []byte, t recType, payload []byte) []byte {
	b = binary.BigEndian.AppendUint32(b, uint32(1+len(payload)))
	sum := crc32.Update(crc32.Checksum([]byte{byte(t)}, crcTable), crcTable, payload)
	b = binary.BigEndian.AppendUint32(b, sum)
	b = append(b, byte(t))
	return append(b, payload...)
}

// record reads the record at off; ok is false at the end, or at a torn or
// corrupt frame.
func record(b []byte, off int) (t recType, payload []byte, next int, ok bool) {
	if len(b)-off < frameHead {
		return 0, nil, off, false
	}
	n := int(binary.BigEndian.Uint32(b[off:]))
	if n < 1 || n > maxRecord+1 || len(b)-off-8 < n {
		return 0, nil, off, false
	}
	body := b[off+8 : off+8+n]
	if crc32.Checksum(body, crcTable) != binary.BigEndian.Uint32(b[off+4:]) {
		return 0, nil, off, false
	}
	return recType(body[0]), body[1:], off + 8 + n, true
}

// meta is what the log keeps beside raft's own state.
type meta struct {
	epoch consensus.Epoch
	// join is the join the log was formatted for, if any.
	join  uint64
	roles map[uint64]consensus.Role
	conf  *pb.ConfState
	// confIndex is the index of the last configuration change applied:
	// one delivered again after a restart is not applied twice.
	confIndex uint64
}

func encodeMeta(m meta) []byte {
	b := binary.BigEndian.AppendUint64(nil, m.epoch.N)
	b = binary.BigEndian.AppendUint64(b, m.epoch.Node)
	b = binary.BigEndian.AppendUint64(b, m.join)
	for _, id := range slices.Sorted(maps.Keys(m.roles)) {
		b = binary.BigEndian.AppendUint64(b, id)
		b = append(b, byte(m.roles[id]))
	}
	return b
}

func decodeMeta(b []byte, m *meta) error {
	if len(b) < 24 || (len(b)-24)%9 != 0 {
		return errCorrupt
	}
	m.epoch = consensus.Epoch{N: binary.BigEndian.Uint64(b), Node: binary.BigEndian.Uint64(b[8:])}
	m.join = binary.BigEndian.Uint64(b[16:])
	m.roles = map[uint64]consensus.Role{}
	for b = b[24:]; len(b) > 0; b = b[9:] {
		m.roles[binary.BigEndian.Uint64(b)] = consensus.Role(b[8])
	}
	return nil
}

func encodeConf(m meta) []byte {
	c, err := proto.Marshal(m.conf)
	if err != nil {
		panic(err)
	}
	return append(binary.BigEndian.AppendUint64(nil, m.confIndex), c...)
}

func decodeConf(b []byte, m *meta) error {
	if len(b) < 8 {
		return errCorrupt
	}
	cs := &pb.ConfState{}
	if proto.Unmarshal(b[8:], cs) != nil {
		return errCorrupt
	}
	m.confIndex, m.conf = binary.BigEndian.Uint64(b), cs
	return nil
}

func mustMarshal(m proto.Message) []byte {
	b, err := proto.Marshal(m)
	if err != nil {
		panic(err)
	}
	return b
}

// frameEntries appends ents as records of at most maxRecord.
func frameEntries(b []byte, ents []*pb.Entry) []byte {
	var rec []byte
	for _, e := range ents {
		eb := mustMarshal(e)
		if len(rec) > 0 && len(rec)+4+len(eb) > maxRecord {
			b, rec = frame(b, recEntries, rec), nil
		}
		rec = binary.BigEndian.AppendUint32(rec, uint32(len(eb)))
		rec = append(rec, eb...)
	}
	if len(rec) > 0 {
		b = frame(b, recEntries, rec)
	}
	return b
}

func decodeEntries(b []byte) ([]*pb.Entry, error) {
	var out []*pb.Entry
	for len(b) > 0 {
		if len(b) < 4 || len(b)-4 < int(binary.BigEndian.Uint32(b)) {
			return nil, errCorrupt
		}
		n := int(binary.BigEndian.Uint32(b))
		e := &pb.Entry{}
		if proto.Unmarshal(b[4:4+n], e) != nil {
			return nil, errCorrupt
		}
		out = append(out, e)
		b = b[4+n:]
	}
	return out, nil
}

// wal appends to the newest file of the log.
type wal struct {
	fs  fsys
	seq uint64
	f   wfile
}

func walName(seq uint64) string { return fmt.Sprintf("%016x%s", seq, walSuffix) }

// write appends records and syncs them: nothing they hold is acted on
// before this returns. A failed sync is never retried: the caller stops.
func (w *wal) write(b []byte) error { return writeSynced(w.f, frame(b, recCommit, nil)) }

func writeSynced(f wfile, b []byte) error {
	if _, err := f.Write(b); err != nil {
		return err
	}
	return f.Sync()
}

func (w *wal) close() {
	if w.f != nil {
		_ = w.f.Close()
		w.f = nil
	}
}

// checkpoint writes the whole state to a new file, syncs it, gives it
// its name in the log, then removes the older files: a file of the log
// always holds a whole checkpoint, and the one before stays until it
// does.
func (w *wal) checkpoint(ms *etcdraft.MemoryStorage, m meta) error {
	snap, err := ms.Snapshot()
	if err != nil {
		return err
	}
	hs, _, err := ms.InitialState()
	if err != nil {
		return err
	}
	first, _ := ms.FirstIndex()
	last, _ := ms.LastIndex()
	b := frame(nil, recBegin, nil)
	b = frame(b, recMeta, encodeMeta(m))
	b = frame(b, recConf, encodeConf(m))
	b = frame(b, recSnap, mustMarshal(snap))
	b = frame(b, recHard, mustMarshal(hs))
	if last >= first {
		ents, err := ms.Entries(first, last+1, ^uint64(0))
		if err != nil {
			return err
		}
		b = frameEntries(b, ents)
	}
	b = frame(b, recEnd, nil)
	seq := w.seq + 1
	tmp := walName(seq) + tmpSuffix
	f, err := w.fs.Create(tmp)
	if err != nil {
		return err
	}
	if err := writeSynced(f, b); err != nil {
		_ = f.Close()
		_ = w.fs.Remove(tmp)
		return err
	}
	if err := w.fs.Rename(tmp, walName(seq)); err != nil {
		_ = f.Close()
		return err
	}
	if err := w.fs.SyncDir(); err != nil {
		_ = f.Close()
		return err
	}
	w.close()
	w.f, w.seq = f, seq
	return w.removeBefore(seq)
}

func (w *wal) removeBefore(seq uint64) error {
	names, err := w.fs.List(walSuffix)
	if err != nil {
		return err
	}
	for _, n := range names {
		var s uint64
		if _, err := fmt.Sscanf(n, "%016x", &s); err == nil && s < seq {
			if err := w.fs.Remove(n); err != nil {
				return err
			}
		}
	}
	return w.fs.SyncDir()
}

// openWAL replays the newest file of the log into a new storage. A
// checkpoint being written when the Node stopped has no name in the log
// yet and is removed; one named in the log was synced whole, so one that
// does not read is corruption, never dropped. ok is false if the
// directory holds no log.
func openWAL(fs fsys) (w *wal, ms *etcdraft.MemoryStorage, m meta, ok bool, err error) {
	tmps, err := fs.List(tmpSuffix)
	if err != nil {
		return nil, nil, meta{}, false, err
	}
	for _, t := range tmps {
		if err := fs.Remove(t); err != nil {
			return nil, nil, meta{}, false, err
		}
	}
	names, err := fs.List(walSuffix)
	if err != nil {
		return nil, nil, meta{}, false, err
	}
	slices.Sort(names)
	for i := len(names) - 1; i >= 0; i-- {
		var seq uint64
		if _, err := fmt.Sscanf(names[i], "%016x", &seq); err != nil {
			continue
		}
		b, err := fs.ReadFile(names[i])
		if err != nil {
			return nil, nil, meta{}, false, err
		}
		ms, m, end, complete, err := replay(b)
		if err != nil {
			return nil, nil, meta{}, false, fmt.Errorf("%s: %w", names[i], err)
		}
		if !complete {
			return nil, nil, meta{}, false, fmt.Errorf("%s: %w", names[i], errCorrupt)
		}
		f, err := fs.Append(names[i], int64(end))
		if err != nil {
			return nil, nil, meta{}, false, err
		}
		w := &wal{fs: fs, seq: seq, f: f}
		if err := w.removeBefore(seq); err != nil {
			_ = f.Close()
			return nil, nil, meta{}, false, err
		}
		return w, ms, m, true, nil
	}
	return &wal{fs: fs}, nil, meta{}, false, nil
}

// replay rebuilds the state one file holds: the checkpoint, ended by
// recEnd, then every write ended by recCommit. end is where the last
// whole write ends; complete says the checkpoint was.
//
// A crash during one write and its sync can leave any part of it
// missing, a hole of zeros or stale data before parts that did reach the
// disk, the write's own recCommit included. Nothing is written after a
// write until its sync returned, so a frame that does not read is
// corruption only when a later write's recCommit follows it: in the
// checkpoint, any recCommit; after it, a second one, the first being
// possibly the torn write's own. Otherwise it is where the crash cut: a
// write cut short is dropped from there on. Damage to the last write
// synced, with nothing after it, cannot be told from a write a crash cut
// short: it is dropped as one.
func replay(b []byte) (ms *etcdraft.MemoryStorage, m meta, end int, complete bool, err error) {
	ms = etcdraft.NewMemoryStorage()
	type rec struct {
		t recType
		p []byte
	}
	var group []rec
	for off := 0; ; {
		t, p, next, ok := record(b, off)
		if ok && off == 0 && t != recBegin {
			ok = false
		}
		if !ok {
			if off == len(b) {
				return ms, m, end, complete, nil
			}
			later := laterCommits(b, off)
			if !complete && later > 0 || complete && later > 1 {
				return nil, m, end, false, errCorrupt
			}
			if !complete {
				return ms, m, 0, false, nil
			}
			return ms, m, end, true, nil
		}
		off = next
		if t != recEnd && t != recCommit {
			if t != recBegin {
				group = append(group, rec{t, p})
			}
			continue
		}
		if t == recEnd {
			complete = true
		}
		for _, r := range group {
			if err := apply(ms, &m, r.t, r.p); err != nil {
				return nil, m, end, false, err
			}
		}
		group, end = nil, off
	}
}

// laterCommits counts the writes ended after the frame at off, which
// does not read. Frames are walked one by one, so the bytes of a
// recCommit inside an entry are never taken for one: from the end the
// damaged frame's length gives, when it still reads, and over bytes that
// hold no frame, from each offset where one reads.
func laterCommits(b []byte, off int) int {
	p := off + 1
	if len(b)-off >= frameHead {
		if n := int(binary.BigEndian.Uint32(b[off:])); n >= 1 && n <= maxRecord+1 && len(b)-off-8 >= n {
			p = off + 8 + n
		}
	}
	count := 0
	for p < len(b) {
		t, _, next, ok := record(b, p)
		if !ok {
			p++
			continue
		}
		if t == recCommit {
			count++
		}
		p = next
	}
	return count
}

// apply replays one record.
func apply(ms *etcdraft.MemoryStorage, m *meta, t recType, p []byte) (err error) {
	switch t {
	case recMeta:
		return decodeMeta(p, m)
	case recConf:
		return decodeConf(p, m)
	case recSnap:
		snap := &pb.Snapshot{}
		if err = proto.Unmarshal(p, snap); err == nil {
			if e := ms.ApplySnapshot(snap); e != nil && !errors.Is(e, etcdraft.ErrSnapOutOfDate) {
				err = e
			}
		}
		return err
	case recHard:
		hs := &pb.HardState{}
		if err = proto.Unmarshal(p, hs); err == nil {
			err = ms.SetHardState(hs)
		}
		return err
	case recEntries:
		var ents []*pb.Entry
		if ents, err = decodeEntries(p); err == nil {
			err = appendEntries(ms, ents)
		}
		return err
	}
	return errCorrupt
}

// appendEntries appends as raft does, refusing a gap instead of
// panicking on it.
func appendEntries(ms *etcdraft.MemoryStorage, ents []*pb.Entry) error {
	if len(ents) == 0 {
		return nil
	}
	last, _ := ms.LastIndex()
	if ents[0].GetIndex() > last+1 {
		return errCorrupt
	}
	return ms.Append(ents)
}
