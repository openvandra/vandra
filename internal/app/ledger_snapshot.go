package app

import (
	"bytes"
	"encoding/gob"
	"errors"
	"fmt"
	"hash/fnv"
	"os"
	"path/filepath"
	"time"

	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// The ledger keeps how far it has read the agents' records in a snapshot,
// so that a Node starting again reads only what they gained since, not
// every record from its start.

const (
	// snapshotVersion changes whenever a snapshot's meaning does; one of
	// another version is read from scratch.
	snapshotVersion = 4
	// maxSnapshot bounds a snapshot read back.
	maxSnapshot = 256 << 20
	// snapshotEvery spaces the snapshots taken while the Node runs.
	snapshotEvery = time.Minute
)

type ledgerSnapshot struct {
	Version int
	// Prices sums the prices the costs were made with.
	Prices [32]byte
	// Book sums how each provider was priced.
	Book     [32]byte
	Files    []snapshotFile
	Seen     []uint64
	Sessions map[string][]byte
	Hours    map[string][]byte
	Latest   map[string]time.Time
	Rooted   map[string]bool
}

type snapshotFile struct {
	Agent string
	File  LedgerFile
	Size  int64
	Mod   time.Time
	Pos   int64
	Meter []byte
}

// seenKey names request id of agent among those counted.
func seenKey(agent, id string) uint64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(agent))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(id))
	return h.Sum64()
}

// save writes the ledger to path, replacing the snapshot there. Called
// only with every sum published.
func (l *ledger) save(path string) error {
	s := ledgerSnapshot{
		Version:  snapshotVersion,
		Prices:   l.pricesSum,
		Book:     l.bookSum,
		Seen:     make([]uint64, 0, len(l.seen)),
		Sessions: make(map[string][]byte, len(l.sessions)),
		Hours:    make(map[string][]byte, len(l.hours)),
		Latest:   l.latest,
		Rooted:   l.rooted,
	}
	for _, f := range l.files {
		s.Files = append(s.Files, snapshotFile{Agent: f.agent, File: f.LedgerFile, Size: f.size, Mod: f.mod, Pos: f.pos, Meter: f.meter.State()})
	}
	for k := range l.seen {
		s.Seen = append(s.Seen, k)
	}
	for id, u := range l.sessions {
		b, err := proto.Marshal(u)
		if err != nil {
			return err
		}
		s.Sessions[id] = b
	}
	for id, h := range l.hours {
		b, err := proto.Marshal(h)
		if err != nil {
			return err
		}
		s.Hours[id] = b
	}
	var buf bytes.Buffer
	if err := gob.NewEncoder(&buf).Encode(&s); err != nil {
		return err
	}
	if buf.Len() > maxSnapshot {
		return fmt.Errorf("app: ledger snapshot of %d bytes", buf.Len())
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, buf.Bytes(), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// restore takes up the snapshot at path, reporting whether there was one
// to take up. One that cannot be read whole is left, and every record read
// again.
func (l *ledger) restore(path string, a *App) (bool, error) {
	st, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if st.Size() > maxSnapshot {
		return false, fmt.Errorf("app: ledger snapshot of %d bytes", st.Size())
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return false, err
	}
	var s ledgerSnapshot
	if err := gob.NewDecoder(bytes.NewReader(b)).Decode(&s); err != nil {
		return false, err
	}
	if s.Version != snapshotVersion {
		return false, nil
	}
	r := newLedger()
	for _, f := range s.Files {
		ag := a.agent(f.Agent)
		m, ok := as[Metered](ag)
		if !ok {
			continue // its agent is no longer offered
		}
		meter := m.Meter()
		if err := meter.Resume(f.Meter); err != nil {
			return false, err
		}
		r.files[f.Agent+"\x00"+f.File.Path] = &ledgerFile{agent: f.Agent, reader: ag, LedgerFile: f.File, size: f.Size, mod: f.Mod, pos: f.Pos, meter: meter}
	}
	for _, k := range s.Seen {
		r.seen[k] = struct{}{}
	}
	for id, b := range s.Sessions {
		u := &apppb.SessionUsage{}
		if err := proto.Unmarshal(b, u); err != nil {
			return false, err
		}
		r.sessions[id] = u
	}
	for id, b := range s.Hours {
		h := &apppb.HourUsage{}
		if err := proto.Unmarshal(b, h); err != nil {
			return false, err
		}
		r.hours[id] = h
	}
	if s.Latest != nil {
		r.latest = s.Latest
	}
	if s.Rooted != nil {
		r.rooted = s.Rooted
	}
	// The rows are not kept across starts: every sum is published again.
	for id := range r.sessions {
		r.dirty[usage+"\x00"+id] = struct{}{}
	}
	for id := range r.hours {
		r.dirty[usageHours+"\x00"+id] = struct{}{}
	}
	r.pricesSum, r.pricesKnown = s.Prices, true
	r.bookSum, r.bookKnown = s.Book, true
	*l = *r
	return true, nil
}
