// Package recordstore keeps, on the asking Node, the records engines give
// its sessions of their conversations, for them to give back.
package recordstore

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Bowl42/vandra/internal/apppb"
	"github.com/Bowl42/vandra/internal/bridge"
	"google.golang.org/protobuf/proto"
)

// The records engines give a session of its conversations are the
// session's own: kept here, under a folder of the session's, one of each
// agent's conversation, whichever Node's engine gave them, and dropped
// with the session. Bounded each by bridge.MaxRecord and bridge.MaxRecordHeads,
// and in all as below, the least recently kept going first.
const (
	maxSessionRecords = 512 << 20
	maxKeptRecords    = 2 << 30
)

// Store keeps sessions' records under Root.
type Store struct {
	Root string

	mu     sync.Mutex
	loaded bool
	// kept are the records kept, by the path of their data less its
	// extension.
	kept map[string]*keptRecord
}

type keptRecord struct {
	session string
	size    int64
	used    time.Time
}

func recordName(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:16])
}

// For is where session keeps the records engines of agent give it of
// conversation, whichever Node they answer on.
func (b *Store) For(session, agent, conversation string) bridge.RecordStore {
	return &recordStore{b: b, session: recordName(session), dir: filepath.Join(b.Root, recordName(session), recordName(agent+"\x00"+conversation))}
}

// Drop removes the records session keeps.
func (b *Store) Drop(session string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.load()
	name := recordName(session)
	for path, r := range b.kept {
		if r.session == name {
			delete(b.kept, path)
		}
	}
	_ = os.RemoveAll(filepath.Join(b.Root, name))
}

// load finds, once, the records kept before this process.
func (b *Store) load() {
	if b.loaded {
		return
	}
	root := b.Root
	b.loaded, b.kept = true, map[string]*keptRecord{}
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() || filepath.Ext(path) != ".data" {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		info, ierr := d.Info()
		if err != nil || ierr != nil {
			return nil
		}
		session, _, _ := strings.Cut(filepath.ToSlash(rel), "/")
		b.kept[strings.TrimSuffix(path, ".data")] = &keptRecord{session: session, size: info.Size(), used: info.ModTime()}
		return nil
	})
}

// prune keeps the records within their bounds, the least recently kept
// going first.
func (b *Store) prune() {
	var total int64
	sessions := map[string]int64{}
	for _, r := range b.kept {
		total += r.size
		sessions[r.session] += r.size
	}
	paths := make([]string, 0, len(b.kept))
	for path := range b.kept {
		paths = append(paths, path)
	}
	slices.SortFunc(paths, func(x, y string) int { return b.kept[x].used.Compare(b.kept[y].used) })
	for _, path := range paths {
		r := b.kept[path]
		if total <= maxKeptRecords && sessions[r.session] <= maxSessionRecords {
			continue
		}
		total -= r.size
		sessions[r.session] -= r.size
		b.remove(path)
	}
}

func (b *Store) remove(path string) {
	delete(b.kept, path)
	_ = os.Remove(path + ".data")
	_ = os.Remove(path + ".head")
}

// recordStore is one session's records of one conversation, in dir: of
// each record, its data, and its head with where its pieces are.
type recordStore struct {
	b            *Store
	session, dir string
}

// readHead is a record's head, then its pieces without their data.
func readHead(path string) (*apppb.BridgeRecords, error) {
	b, err := os.ReadFile(path + ".head")
	if err != nil {
		return nil, err
	}
	h := &apppb.BridgeRecords{}
	if err := proto.Unmarshal(b, h); err != nil || len(h.GetRecords()) == 0 {
		return nil, errors.New("bridge records: a malformed head")
	}
	return h, nil
}

func writeHead(path string, h *apppb.BridgeRecords) error {
	b, err := proto.Marshal(h)
	if err != nil {
		return err
	}
	tmp := path + ".head.tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path+".head")
}

func (s *recordStore) Keep(_ context.Context, rec *apppb.BridgeRecord) error {
	if rec.GetSession() == "" || len(rec.GetSession()) > 256 || len(rec.GetData()) == 0 || len(rec.GetData()) > bridge.MaxRecordPiece ||
		len(rec.GetState()) > bridge.MaxRecordState || rec.GetOffset() < 0 {
		return errors.New("bridge records: a malformed piece")
	}
	s.b.mu.Lock()
	defer s.b.mu.Unlock()
	s.b.load()
	path := filepath.Join(s.dir, recordName(rec.GetSession()))
	h, err := readHead(path)
	if err != nil || rec.GetOffset() == 0 {
		h = &apppb.BridgeRecords{Records: []*apppb.BridgeRecord{{Session: rec.GetSession()}}}
	}
	// Pieces from offset on are given anew: an engine sends again what it
	// did not hear was kept. A record with a piece missing is of no use.
	pieces := h.Records[1:]
	n := slices.IndexFunc(pieces, func(p *apppb.BridgeRecord) bool { return p.GetOffset() >= rec.GetOffset() })
	if n < 0 {
		n = len(pieces)
	}
	end := int64(0)
	if n > 0 {
		end = pieces[n-1].GetOffset() + pieces[n-1].GetSize()
	}
	size := rec.GetOffset() + int64(len(rec.GetData()))
	if end != rec.GetOffset() || size > bridge.MaxRecord || n >= bridge.MaxRecordPieces {
		s.b.remove(path)
		return nil
	}
	if _, ok := s.b.kept[path]; !ok {
		s.makeRoom()
	}
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(path+".data", os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	err = f.Truncate(rec.GetOffset())
	if err == nil {
		_, err = f.WriteAt(rec.GetData(), rec.GetOffset())
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		s.b.remove(path)
		return err
	}
	head := h.Records[0]
	if head.GetSize() > rec.GetOffset() {
		head = &apppb.BridgeRecord{Session: rec.GetSession()}
	}
	if rec.GetState() != nil {
		head = &apppb.BridgeRecord{Session: rec.GetSession(), Size: size, State: rec.GetState()}
	}
	h.Records = append(append([]*apppb.BridgeRecord{head}, pieces[:n]...), &apppb.BridgeRecord{Offset: rec.GetOffset(), Size: int64(len(rec.GetData()))})
	if err := writeHead(path, h); err != nil {
		s.b.remove(path)
		return err
	}
	s.b.kept[path] = &keptRecord{session: s.session, size: size, used: time.Now()}
	s.b.prune()
	return nil
}

// makeRoom makes room in dir for one more record.
func (s *recordStore) makeRoom() {
	var here []string
	for path := range s.b.kept {
		if filepath.Dir(path) == s.dir {
			here = append(here, path)
		}
	}
	slices.SortFunc(here, func(x, y string) int { return s.b.kept[x].used.Compare(s.b.kept[y].used) })
	for len(here) >= bridge.MaxRecordHeads {
		s.b.remove(here[0])
		here = here[1:]
	}
}

func (s *recordStore) Recall(_ context.Context, r *apppb.BridgeRecall) (*apppb.BridgeRecords, error) {
	s.b.mu.Lock()
	defer s.b.mu.Unlock()
	s.b.load()
	if r.GetSession() == "" {
		var paths []string
		for path := range s.b.kept {
			if filepath.Dir(path) == s.dir {
				paths = append(paths, path)
			}
		}
		slices.SortFunc(paths, func(x, y string) int { return s.b.kept[y].used.Compare(s.b.kept[x].used) })
		got := &apppb.BridgeRecords{}
		for _, path := range paths {
			if h, err := readHead(path); err == nil && h.Records[0].GetSize() != 0 {
				got.Records = append(got.Records, h.Records[0])
			}
		}
		return got, nil
	}
	path := filepath.Join(s.dir, recordName(r.GetSession()))
	h, err := readHead(path)
	if errors.Is(err, fs.ErrNotExist) {
		return &apppb.BridgeRecords{}, nil
	}
	if err != nil {
		return nil, err
	}
	n := int(r.GetPiece()) + 1
	if n < 1 || n >= len(h.Records) {
		return &apppb.BridgeRecords{}, nil
	}
	p := h.Records[n]
	f, err := os.Open(path + ".data")
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	data := make([]byte, p.GetSize())
	if _, err := io.ReadFull(io.NewSectionReader(f, p.GetOffset(), p.GetSize()), data); err != nil {
		return nil, err
	}
	if k := s.b.kept[path]; k != nil {
		k.used = time.Now()
	}
	return &apppb.BridgeRecords{Records: []*apppb.BridgeRecord{{Session: h.Records[0].GetSession(), Offset: p.GetOffset(), Data: data}}}, nil
}
