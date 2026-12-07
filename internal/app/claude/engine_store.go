package claude

import (
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/Bowl42/vandra/internal/app/internal/bridgeconv"
	"github.com/Bowl42/vandra/internal/apppb"
)

// A conversation whose run ended to make room goes on in the Claude Code
// session that answered it: resumed, Claude Code sends the model what it
// sent before, which the model reads from its cache. A request carries
// its conversation, but not what the engine's Claude Code adds to it
// where it starts, nor in a form Claude Code takes as its own history:
// only its own record does. So the record is kept as long as the
// session's entry here, in memory, bounded in number, size and age, the
// least recently used going first; and no longer than this process, nor
// past its session's release.
const (
	maxStored      = 512
	maxStoredAge   = 24 * time.Hour
	maxStoredBytes = 4 << 30
)

// stored is an engine session, whose folder holds what Claude Code wrote
// of it; the rest, ids and digests, says which conversation it goes on.
type stored struct {
	id                               string
	group, session, settings, claude string
	conv                             bridgeconv.State
	used                             time.Time
	size                             int64
	// live is set while a run has it; kept while its record holds the
	// conversation as conv says, not while a request may be adding to it.
	live, kept bool
}

// engineStore keeps engine sessions under root: the Exit's own, never
// among the user's projects, which a run's folder only links to while it
// runs.
type engineStore struct {
	root, projects string

	mu    sync.Mutex
	swept bool
	recs  map[string]*stored
}

func (s *engineStore) sessions() string          { return filepath.Join(s.root, "sessions") }
func (s *engineStore) folder(rec *stored) string { return filepath.Join(s.sessions(), rec.id) }

// work is the working directory of rec's runs: Claude Code tells the
// model where it runs, and of a move when resumed elsewhere.
func (s *engineStore) work(rec *stored) string { return filepath.Join(s.root, "work", rec.id) }

// sweep removes, once, what a process that ended without closing left:
// records, working directories and the links to them among projects.
func (s *engineStore) sweep() {
	if s.swept {
		return
	}
	s.swept, s.recs = true, map[string]*stored{}
	if links, err := os.ReadDir(s.projects); err == nil {
		for _, l := range links {
			path := filepath.Join(s.projects, l.Name())
			if target, err := os.Readlink(path); err == nil && l.Type()&fs.ModeSymlink != 0 && filepath.Dir(target) == s.sessions() {
				_ = os.Remove(path)
			}
		}
	}
	s.removeAll()
}

// take has a run resume the session of group that turn goes on from,
// started as settings say: its conversation, and what the run is to be
// given.
func (s *engineStore) take(group, settings string, turn *apppb.BridgeTurn) (*stored, bridgeconv.Conversation, bridgeconv.Input, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sweep()
	var best *stored
	var conv bridgeconv.Conversation
	var in bridgeconv.Input
	for _, rec := range s.recs {
		if rec.live || !rec.kept || rec.group != group || rec.settings != settings || (best != nil && rec.used.Before(best.used)) {
			continue
		}
		c := bridgeconv.Restore(rec.conv)
		if i, ok := c.Follows(turn); ok {
			best, conv, in = rec, c, i
		}
	}
	if best == nil {
		return nil, conv, in, false
	}
	best.live = true
	return best, conv, in, true
}

// create is a new session for a run of group.
func (s *engineStore) create(group, session, settings, claude string) (*stored, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sweep()
	rec := &stored{id: newID(), group: group, session: session, settings: settings, claude: claude, used: time.Now(), live: true}
	if err := os.MkdirAll(s.folder(rec), 0o700); err != nil {
		return nil, err
	}
	s.recs[rec.id] = rec
	return rec, nil
}

// unkeep marks rec as being added to by a request: until kept again, it
// is not resumed.
func (s *engineStore) unkeep(rec *stored) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec.kept = false
}

// keep marks rec as having answered conv up to now.
func (s *engineStore) keep(rec *stored, conv *bridgeconv.Conversation) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec.conv, rec.used, rec.kept = conv.State(), time.Now(), true
}

// resumable says rec, as its run ends, could be resumed: kept, between
// turns. A request may be answering in it otherwise, which ending its
// input would let Claude Code go on with; or it waits on calls, which
// Claude Code, resumed, would tell the model were interrupted.
func (s *engineStore) resumable(rec *stored) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return rec.kept && len(rec.conv.Pending) == 0
}

// release lets rec go as its run ends: resumable, and ended as Claude
// Code ends a session, it waits to be resumed; else it goes.
func (s *engineStore) release(rec *stored, ended bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec.live = false
	if !rec.kept || !ended || len(rec.conv.Pending) != 0 {
		s.remove(rec)
		return
	}
	rec.size = folderSize(s.folder(rec))
	s.prune()
}

// dropSession removes the sessions that answered session, whose requests
// are over; their runs have ended.
func (s *engineStore) dropSession(session string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sweep()
	for _, rec := range s.recs {
		if !rec.live && rec.session == session {
			s.remove(rec)
		}
	}
	_ = os.Remove(s.sessions()) // Only once empty.
}

// close removes every session, as the engine closes, its runs ended.
func (s *engineStore) close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.recs = map[string]*stored{}
	s.removeAll()
}

func (s *engineStore) removeAll() {
	_ = os.RemoveAll(s.sessions())
	_ = os.RemoveAll(filepath.Join(s.root, "work"))
	_ = os.Remove(s.root) // Only once empty.
}

// prune keeps the store within its bounds, the least recently used going
// first; sessions in use stay.
func (s *engineStore) prune() {
	var total int64
	count := 0
	for _, rec := range s.recs {
		if !rec.live && time.Since(rec.used) > maxStoredAge {
			s.remove(rec)
			continue
		}
		total += rec.size
		count++
	}
	for count > maxStored || total > maxStoredBytes {
		var oldest *stored
		for _, rec := range s.recs {
			if !rec.live && (oldest == nil || rec.used.Before(oldest.used)) {
				oldest = rec
			}
		}
		if oldest == nil {
			return
		}
		total -= oldest.size
		count--
		s.remove(oldest)
	}
}

func (s *engineStore) remove(rec *stored) {
	delete(s.recs, rec.id)
	_ = os.RemoveAll(s.folder(rec))
}

func folderSize(dir string) int64 {
	var n int64
	_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			if info, err := d.Info(); err == nil {
				n += info.Size()
			}
		}
		return nil
	})
	return n
}
