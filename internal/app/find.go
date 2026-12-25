package app

import (
	"context"
	"errors"
	"os"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/refs"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	searchQuery = "session.search"
	// indexEvery is how often the agents' files are looked at again
	// without being asked to.
	indexEvery = 15 * time.Second
	// indexChunk bounds what is read of a file before it is kept, so that
	// a long first reading is not lost to a restart.
	indexChunk = 8 << 20
	// maxSearchable bounds the text kept of one message.
	maxSearchable = 64 << 10
	// maxSearchText bounds what is looked for.
	maxSearchText = 256
	maxHits       = 50
)

// pokeSearch asks the index loop to read the agents' files again soon.
func (a *App) pokeSearch() {
	select {
	case a.searchPoke <- struct{}{}:
	default:
	}
}

// searchLoop keeps a.SearchIndex up to date with the agents' files until
// ctx ends.
func (a *App) searchLoop(ctx context.Context) {
	if a.SearchIndex == nil {
		return
	}
	files, err := a.SearchIndex.Files()
	if err != nil {
		return
	}
	ix := &indexer{x: a.SearchIndex, files: files}
	t := time.NewTicker(indexEvery)
	defer t.Stop()
	for {
		if ix.pass(ctx, a) == nil {
			a.indexed.Store(true)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-a.searchPoke:
		}
	}
}

// indexer is what the index loop knows of the files it read.
type indexer struct {
	x     SearchIndex
	files map[string]IndexedFile
}

// pass reads what the agents' main conversations gained since the last
// pass. A file that shrank, went away or now holds another session is read
// again from the start.
func (ix *indexer) pass(ctx context.Context, a *App) error {
	present := map[string]struct{}{}
	failed := map[string]bool{}
	var errs []error
	for _, o := range a.offeredNow() {
		m, ok := as[Metered](o.Agent)
		if !ok {
			continue
		}
		c, cancel := context.WithTimeout(ctx, ledgerTimeout)
		listed, err := m.Ledger(c)
		cancel()
		if err != nil {
			failed[o.ID] = true
			continue
		}
		for _, lf := range listed {
			if !lf.Main {
				continue
			}
			st, err := os.Stat(lf.Path)
			if err != nil || !st.Mode().IsRegular() {
				continue
			}
			present[lf.Path] = struct{}{}
			f := IndexedFile{Path: lf.Path, Agent: o.ID, Native: lf.Native, Size: st.Size(), Mod: st.ModTime().UnixNano()}
			prev, ok := ix.files[lf.Path]
			if ok && prev.Agent == f.Agent && prev.Native == f.Native && prev.Size == f.Size && prev.Mod == f.Mod {
				continue
			}
			if ok && (prev.Agent != f.Agent || prev.Native != f.Native || f.Size < prev.Pos) {
				if err := ix.forget(lf.Path); err != nil {
					errs = append(errs, err)
					continue
				}
			} else if ok {
				f.Pos, f.Project = prev.Pos, prev.Project
			}
			if err := ix.read(ctx, a, o.Agent, f); err != nil {
				errs = append(errs, err)
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
		}
	}
	for path, f := range ix.files {
		if _, ok := present[path]; !ok && !failed[f.Agent] {
			if err := ix.forget(path); err != nil {
				errs = append(errs, err)
			}
		}
	}
	return errors.Join(errs...)
}

func (ix *indexer) forget(path string) error {
	if err := ix.x.Forget(path); err != nil {
		return err
	}
	delete(ix.files, path)
	return nil
}

// read indexes f from f.Pos up to its last whole line within f.Size,
// keeping what it read every indexChunk bytes. Until f's project is known,
// its records are read for the first cwd they name, as the ledger reads
// them for where a session started.
func (ix *indexer) read(ctx context.Context, a *App, agent Agent, f IndexedFile) error {
	var meter Meter
	if m, ok := as[Metered](agent); ok && f.Project == "" {
		meter = m.Meter()
	}
	metered := meter != nil
	var entries []Said
	read := int64(0)
	keep := func(whole bool) error {
		k := f
		// A file kept part way is read on at the next pass.
		if !whole {
			k.Size = -1
		}
		if err := ix.x.Add(k, entries); err != nil {
			return err
		}
		ix.files[f.Path] = k
		entries, read = entries[:0], 0
		return nil
	}
	// Once the project is known, the stream starts again unmetered.
	for {
		err := streamRange(ctx, agent, LineRange{Path: f.Path, From: f.Pos, To: f.Size}, true, meter, func(got []LineRead) error {
			for _, line := range got {
				f.Pos += line.Size
				read += line.Size
				entries = append(entries, said(line.Items, f.Mod)...)
				if meter != nil {
					if cwd := cwdOf(line.Used); cwd != "" {
						f.Project, meter = a.projectOf(cwd), nil
					}
				}
			}
			if read >= indexChunk {
				if err := keep(false); err != nil {
					return err
				}
			}
			if meter == nil && f.Project != "" && metered {
				return errUnmetered
			}
			return nil
		})
		if errors.Is(err, errUnmetered) {
			metered = false
			continue
		}
		if err != nil {
			return err
		}
		// An unfinished last line is read once it ends.
		return keep(true)
	}
}

// errUnmetered stops a stream that need meter its lines no more.
var errUnmetered = errors.New("app: metered no more")

// cwdOf is the first cwd usage names, or "".
func cwdOf(usage []Usage) string {
	for _, u := range usage {
		if u.Cwd != "" {
			return u.Cwd
		}
	}
	return ""
}

// said is the text of what the user and the agent said in the items of
// one line of a transcript; mod stands for when, where the agent does not
// say.
func said(items []*apppb.Item, mod int64) []Said {
	var out []Said
	for _, it := range items {
		var text string
		switch k := it.GetKind().(type) {
		case *apppb.Item_User:
			text = k.User.GetText()
		case *apppb.Item_Agent:
			text = k.Agent.GetText()
		}
		if strings.TrimSpace(text) == "" {
			continue
		}
		at := it.GetAtMs()
		if at == 0 {
			at = mod / int64(time.Millisecond)
		}
		out = append(out, Said{Item: it.GetId(), At: at, Text: truncate(searchText(text), maxSearchable)})
	}
	return out
}

// searcher answers the "search" query.
type searcher struct{ a *App }

func (s searcher) Query(ctx context.Context, peer keywire.Peer, args []byte) ([]byte, error) {
	var q apppb.Search
	if err := proto.Unmarshal(args, &q); err != nil {
		return nil, invalid("malformed search")
	}
	text := strings.TrimSpace(q.GetText())
	if text == "" || len(text) > maxSearchText || !utf8.ValidString(text) {
		return nil, invalid("search for 1 to 256 bytes of text")
	}
	limit := int(q.GetLimit())
	if limit == 0 || limit > maxHits {
		limit = maxHits
	}
	x := s.a.SearchIndex
	if x == nil {
		return nil, &state.Rejection{Code: "unavailable", Message: "this Node keeps no search index"}
	}
	project := q.GetProject()
	if project != "" && !cleanAbs(project) {
		return nil, invalid("search a project by its absolute, clean path")
	}
	hits, err := x.Search(ctx, text, limit, project)
	if err != nil {
		return nil, err
	}
	out := &apppb.SearchResults{Partial: !s.a.indexed.Load()}
	for _, h := range hits {
		out.Hits = append(out.Hits, &apppb.SearchHit{Agent: h.Agent, Native: h.Native, Item: h.Item, AtMs: h.At,
			Before: h.Before, Match: h.Match, After: h.After, Matches: uint32(h.Matches)})
	}
	// A hit names the session here that continues it, for its caller to
	// read with session.read: for a token, only one its scope reaches.
	t, isToken := tokenFrom(ctx, peer)
	if err := s.a.srv.Update(ctx, func(tx state.Tx) error {
		for _, h := range out.Hits {
			id, ok, err := tx.Get(natives, pastID(h.GetAgent(), h.GetNative()))
			if err != nil || !ok {
				if err != nil {
					return err
				}
				continue
			}
			if isToken {
				found, err := loadSession(tx, string(id))
				if err != nil && !isNotFound(err) {
					return err
				}
				if err != nil || !s.a.scopeReaches(t.GetScope(), found) {
					continue
				}
			}
			h.Session, h.Uri = string(id), s.a.sessionURI(string(id))
		}
		return nil
	}); err != nil {
		return nil, err
	}
	return proto.Marshal(out)
}

// vandraLink is a Markdown link to something in the Network, as agents
// write them: its words are what it says.
var vandraLink = regexp.MustCompile(`\[([^\]\n]*)\]\(vandra://[^)\s]*\)`)

// searchText is what search keeps of a message: what another session's
// message says, not its envelope; mentions and links by their names.
func searchText(text string) string {
	return vandraLink.ReplaceAllString(refs.Searchable(opened(text)), "$1")
}
