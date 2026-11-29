package claude

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Bowl42/vandra/internal/app/internal/bridgeconv"
)

// maxRecords bounds the bridged conversations an engine keeps to resume;
// the oldest go first, with their transcripts.
const maxRecords = 256

// engineStore is where the engine keeps what it answered, apart from the
// user's own sessions: an empty working directory every run shares, the
// transcripts Claude Code writes for it, and, by run key, which Claude
// Code session goes on with each bridged conversation.
type engineStore struct {
	dir string

	once sync.Once
	err  error
	// work is the working directory as Claude Code names its folder.
	work string
	mu   sync.Mutex
}

// record is a bridged conversation as kept: the Claude Code session that
// answers it and how far it went.
type record struct {
	Claude string           `json:"claude"`
	Conv   bridgeconv.State `json:"conv"`
}

func (s *engineStore) runs() string        { return filepath.Join(s.dir, "runs") }
func (s *engineStore) seeds() string       { return filepath.Join(s.dir, "seeds") }
func (s *engineStore) transcripts() string { return filepath.Join(s.dir, "transcripts") }

// open makes the store's folders and has Claude Code write the engine's
// transcripts into it: its folder for the working directory, under
// projects, links there. Where no link can be made, as on Windows without
// the right, the folder stays in projects, which History passes over.
func (s *engineStore) open(projects string) (work string, err error) {
	s.once.Do(func() {
		dir := filepath.Join(s.dir, "work")
		for _, d := range []string{dir, s.runs(), s.seeds(), s.transcripts(), projects} {
			if s.err = os.MkdirAll(d, 0o700); s.err != nil {
				return
			}
		}
		// Copies a run left as the engine last ended are no run's now.
		if old, err := filepath.Glob(filepath.Join(s.seeds(), "seed-*.jsonl")); err == nil {
			for _, path := range old {
				_ = os.Remove(path)
			}
		}
		if s.work, s.err = filepath.EvalSymlinks(dir); s.err != nil {
			return
		}
		folder := filepath.Join(projects, projectFolder(s.work))
		if target, err := os.Readlink(folder); err == nil && target == s.transcripts() {
			return
		}
		if st, err := os.Lstat(folder); err == nil && st.IsDir() {
			return
		}
		_ = os.Remove(folder)
		if os.Symlink(s.transcripts(), folder) != nil {
			s.err = os.MkdirAll(folder, 0o700)
		}
	})
	return s.work, s.err
}

func (s *engineStore) path(key string) string { return filepath.Join(s.runs(), key+".json") }

// load is key's record, if kept and its transcript is still there.
func (s *engineStore) load(projects, key string) (record, bool) {
	var rec record
	b, err := os.ReadFile(s.path(key))
	if err != nil || json.Unmarshal(b, &rec) != nil || !isUUID(rec.Claude) {
		return record{}, false
	}
	if _, err := os.Stat(s.transcript(projects, rec.Claude)); err != nil {
		return record{}, false
	}
	return rec, true
}

func (s *engineStore) transcript(projects, id string) string {
	return filepath.Join(projects, projectFolder(s.work), id+".jsonl")
}

// save keeps rec as key's, making room by forgetting the oldest.
func (s *engineStore) save(projects, key string, rec record) error {
	b, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tmp := s.path(key) + ".new"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, s.path(key)); err != nil {
		return err
	}
	s.prune(projects)
	return nil
}

func (s *engineStore) prune(projects string) {
	entries, err := os.ReadDir(s.runs())
	if err != nil || len(entries) <= maxRecords {
		return
	}
	type kept struct {
		name string
		at   time.Time
	}
	var all []kept
	for _, e := range entries {
		if info, err := e.Info(); err == nil && strings.HasSuffix(e.Name(), ".json") {
			all = append(all, kept{e.Name(), info.ModTime()})
		}
	}
	slices.SortFunc(all, func(x, y kept) int { return x.at.Compare(y.at) })
	for _, k := range all[:max(0, len(all)-maxRecords)] {
		path := filepath.Join(s.runs(), k.name)
		var rec record
		if b, err := os.ReadFile(path); err == nil && json.Unmarshal(b, &rec) == nil && isUUID(rec.Claude) {
			_ = os.Remove(s.transcript(projects, rec.Claude))
			_ = os.RemoveAll(filepath.Join(projects, projectFolder(s.work), rec.Claude))
		}
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return
		}
	}
}

// engineFolder names the folder of projects holding the engine's
// transcripts, which are not the user's sessions; "" if there is none.
func (a *Agent) engineFolder() string {
	if a.Engine == "" {
		return ""
	}
	work, err := filepath.EvalSymlinks(filepath.Join(a.Engine, "work"))
	if err != nil {
		return ""
	}
	return projectFolder(work)
}

// seedCopy keeps record in a file of its own for a run to fork.
func (s *engineStore) seedCopy(record []byte) (string, error) {
	f, err := os.CreateTemp(s.seeds(), "seed-*.jsonl")
	if err != nil {
		return "", err
	}
	_, err = f.Write(record)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}
