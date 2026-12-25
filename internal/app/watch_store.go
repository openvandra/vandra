package app

import (
	"encoding/json"
	"slices"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
)

const (
	watchRows         = "watches"
	watchIndex        = "index"
	watchChecks       = 4
	watchWaits        = 4
	watchAttentionKey = "last-attention"
	watchAttentionGap = 15 * time.Second
	watchOutputBytes  = 4 << 10
	watchCaptureBytes = 1 << 20
)

// The command, run state and delivery are Node-private. Only WatchView is
// mirrored to devices. Output awaiting room in the queue has its own row.
type sessionWatch struct {
	ID          string
	Session     string
	Name        string
	Cwd         string
	Argv        []string
	Mode        string
	Until       string
	Every       time.Duration
	TimerAt     time.Time
	Daily       []time.Time
	Prompt      string
	Child       *scheduledChild
	LastSession string
	Timeout     time.Duration
	MaxFires    int
	Hold        bool
	Attention   string
	Secrets     bool
	Created     time.Time
	Expires     time.Time
	Next        time.Time
	Last        time.Time
	Started     time.Time
	LastExit    *int32
	LastResult  string
	Hash        [32]byte
	Fires       int
	Pending     int64
	Deliver     bool
	End         bool
}

func (w *sessionWatch) view() *apppb.WatchView {
	v := &apppb.WatchView{
		NewSession: w.Child != nil, LastSessionId: w.LastSession,
		Id: w.ID, Name: w.Name, CreatedMs: w.Created.UnixMilli(), LastExit: w.LastExit,
		LastResult: w.LastResult, Hold: w.Hold, Attention: w.Attention, Running: !w.Started.IsZero(),
	}
	if !w.Last.IsZero() {
		v.LastMs = w.Last.UnixMilli()
	}
	if !w.Next.IsZero() {
		v.NextMs = w.Next.UnixMilli()
	}
	return v
}

func readWatchRow[T any](tx state.Tx, id string) (T, bool, error) {
	var v T
	b, ok, err := tx.Get(watchRows, id)
	if err != nil || !ok {
		return v, ok, err
	}
	err = json.Unmarshal(b, &v)
	return v, ok, err
}

func putWatchRow(tx state.Tx, id string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return tx.Put(watchRows, id, b)
}

func watchIDs(tx state.Tx) ([]string, error) {
	ids, _, err := readWatchRow[[]string](tx, watchIndex)
	return ids, err
}

func saveWatch(tx state.Tx, s *apppb.Session, w *sessionWatch) error {
	if err := putWatchRow(tx, w.ID, w); err != nil {
		return err
	}
	if i := slices.IndexFunc(s.Watches, func(v *apppb.WatchView) bool { return v.Id == w.ID }); i >= 0 {
		s.Watches[i] = w.view()
	} else {
		s.Watches = append(s.Watches, w.view())
	}
	return saveSession(tx, s)
}

func deleteWatch(tx state.Tx, s *apppb.Session, id string) error {
	ids, err := watchIDs(tx)
	if err != nil {
		return err
	}
	if err := putWatchRow(tx, watchIndex, slices.DeleteFunc(ids, func(v string) bool { return v == id })); err != nil {
		return err
	}
	if err := tx.Delete(watchRows, id); err != nil {
		return err
	}
	if err := tx.Delete(watchRows, "wake/"+id); err != nil {
		return err
	}
	if s != nil {
		s.Watches = slices.DeleteFunc(s.Watches, func(v *apppb.WatchView) bool { return v.Id == id })
	}
	return nil
}

func removeQueuedWatches(tx state.Tx, session, id string) error {
	q, err := loadQueue(tx, session)
	if err != nil {
		return err
	}
	items, err := q.entries()
	if err != nil {
		return err
	}
	for _, m := range items {
		if m.GetWatch() != nil && (id == "" || id == m.GetWatch().GetId()) {
			if err := q.remove(m); err != nil {
				return err
			}
		}
	}
	return nil
}

func (a *App) endSessionWatches(tx state.Tx, s *apppb.Session) error {
	for _, w := range slices.Clone(s.Watches) {
		if err := deleteWatch(tx, s, w.Id); err != nil {
			return err
		}
	}
	a.pokeWatches()
	return removeQueuedWatches(tx, s.Id, "")
}
