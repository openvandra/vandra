package app

import (
	"context"
	"log/slog"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	// elsewhereEvery is how often the agents are asked which sessions run
	// outside this Node.
	elsewhereEvery = 2 * time.Second
	// takeOverTimeout bounds ending a process outside this Node.
	takeOverTimeout = 15 * time.Second
)

// elsewhereLoop keeps Session.elsewhere set on the sessions that processes
// outside this Node run, until ctx ends.
func (a *App) elsewhereLoop(ctx context.Context) {
	var shared bool
	for _, o := range a.offeredNow() {
		_, ok := as[Shared](o.Agent)
		shared = shared || ok
	}
	if !shared {
		return
	}
	// marked are the sessions shown running elsewhere, by agent and native
	// id; those a Node before this one marked are found first.
	marked, err := a.markedElsewhere(ctx)
	if err != nil {
		return
	}
	t := time.NewTicker(elsewhereEvery)
	defer t.Stop()
	for {
		now := a.listElsewhere(ctx)
		a.outside.Store(&now)
		if err := a.publishElsewhere(ctx, now, marked); err != nil && ctx.Err() == nil {
			slog.Warn("sessions running elsewhere not shown", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-a.elsewherePoke:
		case ask := <-a.takeOvers:
			a.endElsewhere(ctx, ask)
		}
	}
}

// takeOverAsk is a session whose process outside this Node is to end.
type takeOverAsk struct{ agent, native string }

func (a *App) endElsewhere(ctx context.Context, ask takeOverAsk) {
	for _, o := range a.offeredNow() {
		sh, ok := as[Shared](o.Agent)
		if !ok || o.ID != ask.agent {
			continue
		}
		c, cancel := context.WithTimeout(ctx, takeOverTimeout)
		err := sh.TakeOver(c, ask.native)
		cancel()
		if err != nil && ctx.Err() == nil {
			slog.Warn("session not taken over", "error", err)
		}
	}
}

// listElsewhere asks every agent that can tell which of its sessions run
// outside this Node; one that fails lists none.
func (a *App) listElsewhere(ctx context.Context) map[string]*apppb.Elsewhere {
	now := map[string]*apppb.Elsewhere{}
	for _, o := range a.offeredNow() {
		sh, ok := as[Shared](o.Agent)
		if !ok {
			continue
		}
		list, err := sh.Elsewhere(ctx)
		if err != nil {
			continue
		}
		for _, out := range list {
			if out.Native != "" && len(out.Native) <= maxNative {
				now[pastID(o.ID, out.Native)] = &apppb.Elsewhere{Busy: out.Busy, Terminal: out.Terminal}
			}
		}
	}
	return now
}

// publishElsewhere sets elsewhere as now has it on each session and past
// session, among those now names and those marked before.
func (a *App) publishElsewhere(ctx context.Context, now map[string]*apppb.Elsewhere, marked map[string]struct{}) error {
	next := map[string]struct{}{}
	err := a.srv.Update(ctx, func(tx state.Tx) error {
		clear(next)
		check := func(key string) error {
			want := now[key]
			if want != nil {
				next[key] = struct{}{}
			}
			if err := markPast(tx, key, want); err != nil {
				return err
			}
			id, ok, err := tx.Get(natives, key)
			if err != nil || !ok {
				return err
			}
			s, err := loadSession(tx, string(id))
			if err != nil {
				// Gone since: nothing to show.
				return nil
			}
			want = a.busySince(s, want)
			if proto.Equal(s.GetElsewhere(), want) {
				return nil
			}
			s.Elsewhere = want
			if want != nil {
				if err := a.endSessionWatches(tx, s); err != nil {
					return err
				}
			}
			return saveSession(tx, s)
		}
		for key := range now {
			if err := check(key); err != nil {
				return err
			}
		}
		for key := range marked {
			if _, ok := now[key]; !ok {
				if err := check(key); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err == nil {
		clear(marked)
		for key := range next {
			marked[key] = struct{}{}
		}
	}
	return err
}

// busySince is want with when its turn began: as s had it while it
// stays busy, else now.
func (a *App) busySince(s *apppb.Session, want *apppb.Elsewhere) *apppb.Elsewhere {
	if !want.GetBusy() {
		return want
	}
	want = proto.CloneOf(want)
	if had := s.GetElsewhere(); had.GetBusy() {
		want.SinceMs, want.Epoch, want.Start = had.GetSinceMs(), had.GetEpoch(), had.Start
		return want
	}
	want.SinceMs = time.Now().UnixMilli()
	if epoch, head := a.transcripts.head(s.GetId()); epoch != nil {
		want.Epoch, want.Start = epoch, &head
	}
	return want
}

// markPast sets the elsewhere of past session id, if listed.
func markPast(tx state.Tx, id string, want *apppb.Elsewhere) error {
	b, ok, err := tx.Get(history, id)
	if err != nil || !ok {
		return err
	}
	p := &apppb.PastSession{}
	if err := proto.Unmarshal(b, p); err != nil || proto.Equal(p.GetElsewhere(), want) {
		return nil
	}
	p.Elsewhere = want
	if b, err = proto.Marshal(p); err != nil {
		return err
	}
	return tx.Put(history, id, b)
}

// markedElsewhere finds the sessions and past sessions shown running
// elsewhere, as a Node before this one left them.
func (a *App) markedElsewhere(ctx context.Context) (map[string]struct{}, error) {
	marked := map[string]struct{}{}
	err := a.eachEntity(ctx, sessions, func(b []byte) {
		s := &apppb.Session{}
		if proto.Unmarshal(b, s) == nil && s.GetElsewhere() != nil {
			marked[pastID(s.GetAgent(), s.GetNative())] = struct{}{}
		}
	})
	if err != nil {
		return nil, err
	}
	err = a.eachEntity(ctx, history, func(b []byte) {
		p := &apppb.PastSession{}
		if proto.Unmarshal(b, p) == nil && p.GetElsewhere() != nil {
			marked[p.GetId()] = struct{}{}
		}
	})
	return marked, err
}

// eachEntity calls f with every entity in collection.
func (a *App) eachEntity(ctx context.Context, collection string, f func([]byte)) error {
	return a.eachRow(ctx, collection, func(row state.Row) error {
		f(row.Data)
		return nil
	})
}

func (a *App) eachRow(ctx context.Context, collection string, f func(state.Row) error) error {
	var after uint64
	for {
		page, err := a.srv.Read(ctx, collection, after, sessionPage, 4<<20)
		if err != nil {
			return err
		}
		for _, e := range page.Rows {
			after = e.Version
			if !e.Deleted {
				if err := f(e); err != nil {
					return err
				}
			}
		}
		if len(page.Rows) == 0 || after >= page.Head {
			return nil
		}
	}
}

// takeOver ends the process outside this Node running a session, so that
// this Node runs it from then on.
func (a *App) takeOver(tx state.Tx, m *apppb.TakeOver) error {
	s, err := loadSession(tx, m.GetSessionId())
	if err != nil {
		return err
	}
	if s.GetElsewhere() == nil {
		return &state.Rejection{Code: "not_elsewhere", Message: "no process outside this Node runs the session"}
	}
	// Ended by the elsewhere loop, which shows the session as this Node's
	// once it has.
	select {
	case a.takeOvers <- takeOverAsk{s.GetAgent(), s.GetNative()}:
		return nil
	default:
		return &state.Rejection{Code: "busy", Message: "too many sessions are being taken over"}
	}
}

// pokeElsewhere asks the elsewhere loop to look again now.
func (a *App) pokeElsewhere() {
	select {
	case a.elsewherePoke <- struct{}{}:
	default:
	}
}
