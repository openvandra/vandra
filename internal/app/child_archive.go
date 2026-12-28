package app

import (
	"context"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	// childQuiet is how long a session another started rests untouched
	// before the Node archives it: agents seldom archive what they start.
	childQuiet = 24 * time.Hour
	// childSweepEvery is how often the Node looks for such sessions, and
	// childSweepMost how many it archives at a time.
	childSweepEvery = 10 * time.Minute
	childSweepMost  = 16
	// childSweepRows bounds the sessions a sweep reads.
	childSweepRows = 64
)

// childSweep is where the last sweep stopped: the version of the last
// session it read.
type childSweep struct {
	sync.Mutex
	after uint64
}

// childArchiveLoop archives sessions other sessions started once they have
// rested for childQuiet, until ctx ends.
func (a *App) childArchiveLoop(ctx context.Context) {
	t := time.NewTicker(childSweepEvery)
	defer t.Stop()
	for {
		if _, _, err := a.archiveQuietChildren(ctx, time.Now()); err != nil && ctx.Err() == nil {
			slog.Warn("quiet child sessions not archived", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// archiveQuietChildren archives, at now, at most childSweepMost sessions
// that are quiet children, each alone: those it started are judged on
// their own. It goes on from where the last sweep stopped, through at
// most childSweepRows sessions, so that a sweep's work is bounded and
// those it passes over hold back none after them. It says how many it
// archived and how many sessions it read.
func (a *App) archiveQuietChildren(ctx context.Context, now time.Time) (archived, read int, err error) {
	a.childSweep.Lock()
	defer a.childSweep.Unlock()
	after := a.childSweep.after
	defer func() { a.childSweep.after = after }()
	for read < childSweepRows && archived < childSweepMost {
		page, err := a.srv.Read(ctx, sessions, after, min(sessionPage, childSweepRows-read), 4<<20)
		if err != nil {
			return archived, read, err
		}
		for _, e := range page.Rows {
			if read == childSweepRows || archived == childSweepMost {
				return archived, read, nil
			}
			read++
			after = e.Version
			s := &apppb.Session{}
			if e.Deleted || proto.Unmarshal(e.Data, s) != nil || !quietChild(s, now) {
				continue
			}
			ok, err := a.archiveQuiet(ctx, s.GetId(), now)
			if err != nil {
				return archived, read, err
			}
			if ok {
				archived++
			}
		}
		if len(page.Rows) == 0 || after >= page.Head {
			// Round again from the start next time.
			after = 0
			break
		}
	}
	return archived, read, nil
}

// archiveQuiet archives session id, and none it started, if it is a
// quiet child at now, and says whether it did.
func (a *App) archiveQuiet(ctx context.Context, id string, now time.Time) (bool, error) {
	done := false
	var archivedViewers map[string][]uint64
	err := a.srv.Update(ctx, func(tx state.Tx) error {
		done = false
		archivedViewers = nil
		s, err := loadSession(tx, id)
		if isNotFound(err) {
			return nil
		}
		if err != nil || !quietChild(s, now) {
			return err
		}
		if quiet, err := restedSince(tx, s, now); err != nil || !quiet {
			return err
		}
		if q, err := loadQueue(tx, id); err != nil || len(q.index.GetOrder()) > 0 {
			return err
		}
		if err := a.unlistOnly(tx, s); err != nil {
			return err
		}
		done = true
		archivedViewers = a.pluginTerminals.snapshotSessions(s.Id)
		return nil
	})
	if err == nil && done {
		a.pluginTerminals.retireAll(archivedViewers)
	}
	return done, err
}

// quietChild says whether s, as it stands, is one the Node may archive at
// now: started by another session and known never written in through a
// client,
// listed, at rest, with nothing of its own still under way, and untouched
// since before childQuiet.
func quietChild(s *apppb.Session, now time.Time) bool {
	if s.GetParent() == "" || s.UserSent == nil || s.GetUserSent() || s.GetUnlisted() || s.GetRemoved() || s.GetElsewhere() != nil ||
		s.GetState() != apppb.SessionState_SESSION_STATE_IDLE || s.GetRetry() != nil ||
		len(s.GetBackground()) > 0 || len(s.GetWatches()) > 0 || anyRunning(s.GetSubagents()) || slices.ContainsFunc(s.GetAsks(), func(k *apppb.Ask) bool { return waiting(k.GetStatus()) }) {
		return false
	}
	return now.Sub(time.UnixMilli(max(s.GetCreatedMs(), s.GetActiveMs()))) >= childQuiet
}

// restedSince says whether s's latest turn, if any, ended before childQuiet
// at now.
func restedSince(tx state.Tx, s *apppb.Session, now time.Time) (bool, error) {
	if s.GetTurns() == 0 {
		return true, nil
	}
	t, ok, err := loadTurn(tx, s.GetId(), turnID(s.GetTurns()))
	if err != nil || !ok {
		return ok, err
	}
	return now.Sub(time.UnixMilli(t.GetEndedMs())) >= childQuiet, nil
}
