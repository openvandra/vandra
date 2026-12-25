package app

import (
	"context"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/agentprocess"
	"github.com/openvandra/vandra/internal/apppb"
)

// TerminalNamer reads the CLI's title for the held process. Once identified,
// its conversation can be looked up even after the viewer disconnects.
type TerminalNamer interface {
	TerminalTitle(ctx context.Context, pid int, conversation string) (string, string)
}

func terminalFallbackTitle(s *apppb.Session) string {
	location := s.Branch
	if location == "" {
		location = filepath.Base(s.Cwd)
	}
	suffix := " · " + s.Id[:6]
	return truncate(location, maxTitle-len(suffix)) + suffix
}

type terminalTitleWatch struct {
	agent    string
	pid      int
	active   atomic.Int64
	detached atomic.Bool
	// Only the background loop writes these.
	conversation string
	title        string
}

func (w *terminalTitleWatch) touch() { w.active.Store(time.Now().Unix()) }

func (a *App) terminalTitleLoop(ctx context.Context) {
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-tick.C:
			a.refreshTerminalTitles(ctx, now)
		}
	}
}

func (a *App) refreshTerminalTitles(ctx context.Context, now time.Time) {
	a.terminalTitles.Range(func(key, value any) bool {
		id, w := key.(string), value.(*terminalTitleWatch)
		idle := now.Sub(time.Unix(w.active.Load(), 0)) > time.Minute
		if w.detached.Load() && idle {
			a.terminalTitles.CompareAndDelete(id, w)
			return true
		}
		a.refreshTerminalTitle(ctx, id, w)
		return ctx.Err() == nil
	})
}

func (a *App) refreshTerminalTitle(ctx context.Context, id string, w *terminalTitleWatch) {
	lease, _ := a.gens.tryAcquire(w.agent)
	if lease == nil {
		return
	}
	defer lease.release()
	namer, ok := as[TerminalNamer](lease.Agent)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	pid := w.pid
	if w.detached.Load() && w.conversation != "" {
		pid = 0
	}
	conversation, title := namer.TerminalTitle(ctx, pid, w.conversation)
	if conversation == "" || len(conversation) > maxNative {
		return
	}
	title = TranscriptTitle(title)
	if (conversation == w.conversation && title == w.title) || strings.ContainsFunc(title, unicode.IsControl) {
		return
	}
	if conversation != w.conversation {
		a.terminalLifecycle.Lock()
		defer a.terminalLifecycle.Unlock()
		if current, _ := a.terminalTitles.Load(id); current != w {
			return
		}
		// A discovery that raced a detach must still belong to this holder.
		if w.detached.Load() {
			h, err := agentprocess.Attach(ctx, filepath.Join(a.TerminalHolds, "t-"+id+".sock"))
			if err != nil {
				return
			}
			h.Release()
			if h.Pid != w.pid {
				a.terminalTitles.CompareAndDelete(id, w)
				return
			}
		}
	}
	err := a.srv.Update(ctx, func(tx state.Tx) error {
		current, _ := a.terminalTitles.Load(id)
		if current != w {
			return nil
		}
		s, err := loadSession(tx, id)
		if err != nil {
			return err
		}
		if s.Unlisted || !s.NativeTerminal {
			a.terminalTitles.CompareAndDelete(id, w)
			return nil
		}
		changed := s.Native != conversation
		if changed {
			if s.Native != "" {
				if err := unbindNative(tx, s); err != nil {
					return err
				}
			}
			s.Native = conversation
			if err := a.bindNative(tx, s); err != nil {
				return err
			}
		}
		if !s.Named {
			if title != "" {
				s.Title = title
			} else if changed {
				s.Title = terminalFallbackTitle(s)
			}
		}
		return saveSession(tx, s)
	})
	if err == nil {
		w.conversation, w.title = conversation, title
	}
}
