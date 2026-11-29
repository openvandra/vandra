package app

import (
	"context"
	"log/slog"
	"time"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const loadingName = "loading"

// loadEvery is how long a refresh reads before the "loading" collection
// shows it, and how often the collection changes at most: a few times a
// second, however many transcripts are read.
const loadEvery = 250 * time.Millisecond

// loadProgress is how far a refresh has read: read of total bytes of the
// transcript's files, since it began.
type loadProgress struct {
	since       time.Time
	read, total int64
}

// loading is how far each refresh running has read, of those that began
// at least after before now, by session.
func (t *transcripts) loading(now time.Time, after time.Duration) map[string]*apppb.TranscriptLoad {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := map[string]*apppb.TranscriptLoad{}
	for s, x := range t.indexes {
		if p := x.reading.Load(); p != nil && now.Sub(p.since) >= after {
			out[s] = &apppb.TranscriptLoad{Read: uint64(p.read), Total: uint64(p.total)}
		}
	}
	return out
}

// loadFeed keeps a collection of how far transcripts are read as source
// says, changing it at most once every every: woken by poke, it looks
// every every until source has nothing and what it showed is gone.
type loadFeed struct {
	every  time.Duration
	poke   <-chan struct{}
	source func() map[string]*apppb.TranscriptLoad
	// write puts the rows of set and deletes those of gone.
	write func(ctx context.Context, set map[string]*apppb.TranscriptLoad, gone []string) error
}

func (f loadFeed) run(ctx context.Context) {
	shown := map[string]*apppb.TranscriptLoad{}
	t := time.NewTicker(f.every)
	defer t.Stop()
	for {
		if len(shown) == 0 {
			select {
			case <-ctx.Done():
				return
			case <-f.poke:
			}
			t.Reset(f.every)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		now := f.source()
		set := map[string]*apppb.TranscriptLoad{}
		for s, p := range now {
			if !proto.Equal(shown[s], p) {
				set[s] = p
			}
		}
		var gone []string
		for s := range shown {
			if _, ok := now[s]; !ok {
				gone = append(gone, s)
			}
		}
		if len(set) == 0 && len(gone) == 0 {
			continue
		}
		if err := f.write(ctx, set, gone); err != nil {
			if ctx.Err() == nil {
				slog.Warn("transcript loading not shown", "error", err)
			}
			continue
		}
		shown = now
	}
}

// loadingLoop keeps the "loading" collection as the transcripts' refreshes
// read, until ctx ends.
func (a *App) loadingLoop(ctx context.Context) {
	loadFeed{
		every:  loadEvery,
		poke:   a.loadPoke,
		source: func() map[string]*apppb.TranscriptLoad { return a.transcripts.loading(time.Now(), loadEvery) },
		write: func(ctx context.Context, set map[string]*apppb.TranscriptLoad, gone []string) error {
			return a.srv.Update(ctx, func(tx state.Tx) error {
				for s, p := range set {
					b, err := proto.Marshal(p)
					if err != nil {
						return err
					}
					if err := tx.Put(loadingName, s, b); err != nil {
						return err
					}
				}
				for _, s := range gone {
					if err := tx.Delete(loadingName, s); err != nil {
						return err
					}
				}
				return nil
			})
		},
	}.run(ctx)
}

// pokeLoading asks the loading loop to look again.
func (a *App) pokeLoading() {
	select {
	case a.loadPoke <- struct{}{}:
	default:
	}
}
