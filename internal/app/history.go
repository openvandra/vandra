package app

import (
	"cmp"
	"context"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/refs"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	// maxHistory bounds the sessions listed per agent.
	maxHistory = 200
	// historyTimeout bounds one agent's listing.
	historyTimeout = 30 * time.Second
)

func pastID(agent, native string) string { return agent + ":" + native }

// historyLoop rebuilds "history" from each agent's own history whenever a
// refresh is asked for, until ctx ends. Asks made during a refresh
// coalesce into one more.
func (a *App) historyLoop(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-a.refresh:
		}
		a.readHistory(ctx)
	}
}

// readHistory lists every agent's history at once and publishes it. An
// agent whose listing fails keeps what it last listed.
func (a *App) readHistory(ctx context.Context) {
	offered := a.offeredNow()
	found := make([][]Past, len(offered))
	ok := make([]bool, len(offered))
	var wg sync.WaitGroup
	for i, o := range offered {
		wg.Go(func() {
			c, cancel := context.WithTimeout(ctx, historyTimeout)
			defer cancel()
			if _, terminal := as[TerminalAgent](o.Agent); terminal {
				native, listErr := o.Agent.History(c, maxHistory)
				// A slow native command must not consume the budget for durable reads.
				read, stopRead := context.WithTimeout(ctx, historyTimeout)
				defer stopRead()
				if listErr != nil {
					native = nil
					for id := range a.listed[o.ID] {
						row, exists, err := a.srv.Get(read, history, id)
						if err != nil {
							return
						}
						var previous apppb.PastSession
						if exists && proto.Unmarshal(row.Data, &previous) == nil {
							native = append(native, Past{Native: previous.GetNative(), Cwd: previous.GetCwd(), Title: previous.GetTitle(), Updated: time.UnixMilli(previous.GetUpdatedMs()), Branch: previous.GetBranch()})
						}
					}
				}
				past, err := a.savedTerminalHistory(read, o.ID, native)
				if err != nil {
					return
				}
				seen := make(map[string]int, len(past))
				for index, p := range past {
					seen[p.Native] = index
				}
				for _, p := range native {
					if index, exists := seen[p.Native]; exists {
						if p.Updated.After(past[index].Updated) {
							past[index].Updated = p.Updated
						}
						continue
					}
					seen[p.Native] = len(past)
					past = append(past, p)
				}
				slices.SortFunc(past, func(a, b Past) int { return b.Updated.Compare(a.Updated) })
				found[i], ok[i] = past[:min(len(past), maxHistory)], true
				return
			}

			past, err := o.Agent.History(c, maxHistory)
			found[i], ok[i] = past, err == nil
		})
	}
	wg.Wait()
	for i, o := range offered {
		if ok[i] {
			_ = a.publishHistory(ctx, o.ID, found[i])
		}
	}
}

// savedTerminalHistory recovers the directory and title of legacy managed
// sessions from the Node's durable rows, without starting the managed agent.
func (a *App) savedTerminalHistory(ctx context.Context, agent string, native []Past) ([]Past, error) {
	wanted := make(map[string]int, len(native))
	for index, p := range native {
		wanted[p.Native] = index
	}
	var past []Past
	var after uint64
	for {
		page, err := a.srv.Read(ctx, sessions, after, sessionPage, 4<<20)
		if err != nil {
			return nil, err
		}
		for _, row := range page.Rows {
			after = row.Version
			if row.Deleted {
				continue
			}
			var s apppb.Session
			if proto.Unmarshal(row.Data, &s) != nil || s.GetAgent() != agent || s.GetNativeTerminal() || s.GetNative() == "" {
				continue
			}
			p := Past{Native: s.GetNative(), Cwd: s.GetCwd(), Title: s.GetTitle(), Branch: s.GetBranch(), Updated: time.UnixMilli(max(s.GetCreatedMs(), s.GetActiveMs()))}
			if index, exists := wanted[p.Native]; exists {
				if native[index].Updated.After(p.Updated) {
					p.Updated = native[index].Updated
				}
				native[index] = p
			}
			past = append(past, p)
		}
		slices.SortFunc(past, func(a, b Past) int {
			if n := b.Updated.Compare(a.Updated); n != 0 {
				return n
			}
			return cmp.Compare(a.Native, b.Native)
		})
		past = past[:min(len(past), maxHistory)]
		if len(page.Rows) == 0 || after >= page.Head {
			return past, nil
		}
	}
}

func (a *App) publishHistory(ctx context.Context, agent string, past []Past) error {
	if len(past) > maxHistory {
		past = past[:maxHistory]
	}
	// The directories are read before the transaction; project ownership
	// is read in it.
	var dirs []string
	for _, p := range past {
		if p.Cwd != "" {
			dirs = append(dirs, p.Cwd)
		}
	}
	spots := a.looking.look(ctx, dirs)

	var outside map[string]*apppb.Elsewhere
	if o := a.outside.Load(); o != nil {
		outside = *o
	}
	listed := map[string]struct{}{}
	err := a.srv.Update(ctx, func(tx state.Tx) error {
		clear(listed)
		for _, p := range past {
			if p.Native == "" || len(p.Native) > maxNative {
				continue
			}
			id := pastID(agent, p.Native)
			session, _, err := tx.Get(natives, id)
			if err != nil {
				return err
			}
			w, err := a.pastPlace(tx, id, p.Cwd, spots)
			if err != nil {
				return err
			}
			bound, err := pastSession(tx, string(session))
			if err != nil {
				return err
			}
			home := w.home || bound.GetScratch()
			if !home && bound == nil {
				home, err = a.isScratch(tx, filepath.Clean(p.Cwd))
				if err != nil {
					return err
				}
			}
			title := bound.GetTitle()
			if title == "" {
				title = TranscriptTitle(p.Title)
			}
			b, err := proto.Marshal(&apppb.PastSession{
				Id:        id,
				Agent:     agent,
				Native:    p.Native,
				Cwd:       p.Cwd,
				Title:     title,
				UpdatedMs: p.Updated.UnixMilli(),
				Session:   string(session),
				Checkout:  w.checkout,
				Home:      home,
				Gone:      w.gone,
				Elsewhere: outside[id],
				Removed:   w.removed,
				Branch:    pastBranch(p.Branch),
			})
			if err != nil {
				return err
			}
			if err := tx.Put(history, id, b); err != nil {
				return err
			}
			listed[id] = struct{}{}
		}
		for id := range a.listed[agent] {
			if _, ok := listed[id]; !ok {
				if err := tx.Delete(history, id); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err == nil {
		a.listed[agent] = listed
	}
	return err
}

// pastWhere is where a past session ran, as its history entry says.
type pastWhere struct {
	checkout      string
	home          bool
	gone, removed bool
}

// pastPlace places the past session id that ran in cwd. One whose
// directory could not be read in time stays where its entry last placed
// it.
func (a *App) pastPlace(tx state.Tx, id, cwd string, spots map[string]spot) (pastWhere, error) {
	if cwd == "" {
		return pastWhere{}, nil
	}
	sp, ok := spots[cwd]
	if !ok {
		w := pastWhere{checkout: agentCheckoutOf(cwd), home: a.Home != "" && filepath.Clean(cwd) == a.Home}
		b, found, err := tx.Get(history, id)
		if err != nil || !found {
			return w, err
		}
		old := &apppb.PastSession{}
		if err := proto.Unmarshal(b, old); err != nil {
			return w, err
		}
		w.checkout, w.gone, w.removed = old.GetCheckout(), old.GetGone(), old.GetRemoved()
		return w, nil
	}
	checkout, home, err := a.placeIn(tx, sp)
	if err != nil {
		return pastWhere{}, err
	}
	gone := !sp.exists
	if checkout != "" {
		gone = !sp.checkoutExists
	}
	return pastWhere{checkout: checkout, home: home, gone: gone, removed: !sp.exists}, nil
}

// refreshHistory asks the history loop to run again.
func (a *App) refreshHistory(state.Tx, *apppb.RefreshHistory) error {
	a.pokeHistory()
	return nil
}

// pokeHistory asks the history loop to run again; asks made while one is
// pending coalesce.
func (a *App) pokeHistory() {
	select {
	case a.refresh <- struct{}{}:
	default:
	}
}

func pastSession(tx state.Tx, session string) (*apppb.Session, error) {
	if session == "" {
		return nil, nil
	}
	b, ok, err := tx.Get(sessions, session)
	if err != nil || !ok {
		return nil, err
	}
	s := &apppb.Session{}
	if proto.Unmarshal(b, s) != nil {
		return nil, nil
	}
	return s, nil
}

// syncPastTitle gives the history entry s continues s's title, so that
// what stands for s once it is archived keeps its name.
func syncPastTitle(tx state.Tx, s *apppb.Session) error {
	if s.GetNative() == "" || s.GetTitle() == "" {
		return nil
	}
	id := pastID(s.GetAgent(), s.GetNative())
	b, ok, err := tx.Get(history, id)
	if err != nil || !ok {
		return err
	}
	p := &apppb.PastSession{}
	if err := proto.Unmarshal(b, p); err != nil || p.GetTitle() == s.GetTitle() {
		return err
	}
	p.Title = s.GetTitle()
	if b, err = proto.Marshal(p); err != nil {
		return err
	}
	return tx.Put(history, id, b)
}

// maxPastTitle is how many characters of a past session's title are kept.
const maxPastTitle = 80

// TranscriptTitle bounds a title read from an agent: either a title
// of its own or the first prompt, which can run to many lines. Only the
// first line with text is kept, cut short as a new session's title is,
// and within the bytes a title may take. A message another session sent
// is named by what it says, not by its envelope.
func TranscriptTitle(s string) string {
	for line := range strings.Lines(refs.Title(opened(s))) {
		if line = strings.TrimSpace(line); line != "" {
			if r := []rune(line); len(r) > maxPastTitle || len(line) > maxTitle {
				line = truncate(string(r[:min(len(r), maxPastTitle-1)]), maxTitle-len("…")) + "…"
			}
			return line
		}
	}
	return ""
}

// truncate cuts s to at most n bytes without splitting a UTF-8 sequence.
func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && s[n]&0xc0 == 0x80 {
		n--
	}
	return s[:n]
}
