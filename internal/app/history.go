package app

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/refs"
	"github.com/Bowl42/vandra/internal/apppb"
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

func (a *App) publishHistory(ctx context.Context, agent string, past []Past) error {
	if len(past) > maxHistory {
		past = past[:maxHistory]
	}
	// Project ownership is read inside the publishing transaction.
	type where struct {
		checkout string
		home     bool
		gone     bool
		removed  bool
	}
	places := make([]where, len(past))
	gone := map[string]bool{}
	// Each directory is looked at once.
	isGone := func(dir string) bool {
		if g, ok := gone[dir]; ok {
			return g
		}
		gone[dir] = !dirExists(dir)
		return gone[dir]
	}

	var outside map[string]*apppb.Elsewhere
	if o := a.outside.Load(); o != nil {
		outside = *o
	}
	listed := map[string]struct{}{}
	err := a.srv.Update(ctx, func(tx state.Tx) error {
		clear(listed)
		for i, p := range past {
			var err error
			places[i].checkout, places[i].home, err = a.placeIn(tx, p.Cwd)
			if err != nil {
				return err
			}
			if p.Cwd != "" {
				dir := places[i].checkout
				if dir == "" {
					dir = p.Cwd
				}
				places[i].gone = isGone(dir)
				places[i].removed = isGone(p.Cwd)
			}
			if p.Native == "" || len(p.Native) > maxNative {
				continue
			}
			id := pastID(agent, p.Native)
			session, _, err := tx.Get(natives, id)
			if err != nil {
				return err
			}
			title, err := pastTitle(tx, string(session), p.Title)
			if err != nil {
				return err
			}
			b, err := proto.Marshal(&apppb.PastSession{
				Id:        id,
				Agent:     agent,
				Native:    p.Native,
				Cwd:       p.Cwd,
				Title:     title,
				UpdatedMs: p.Updated.UnixMilli(),
				Session:   string(session),
				Checkout:  places[i].checkout,
				Home:      places[i].home,
				Gone:      places[i].gone,
				Elsewhere: outside[id],
				Removed:   places[i].removed,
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

// pastTitle is the title of the Vandra session continuing a past one, which
// can have been renamed or named by the Node, or else the agent's own.
func pastTitle(tx state.Tx, session, agentTitle string) (string, error) {
	if session != "" {
		b, ok, err := tx.Get(sessions, session)
		if err != nil {
			return "", err
		}
		s := &apppb.Session{}
		if ok && proto.Unmarshal(b, s) == nil && s.GetTitle() != "" {
			return s.GetTitle(), nil
		}
	}
	return TranscriptTitle(agentTitle), nil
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
