package app

import (
	"cmp"
	"context"
	"slices"
)

// maxWarm bounds the transcripts indexed on starting, ahead of anyone
// opening them: those of the sessions changed last.
const maxWarm = 16

// warmTranscripts indexes the transcripts of the sessions changed last, so
// that the first to open one after the Node starts need not wait for its
// whole file to be read.
func (a *App) warmTranscripts(ctx context.Context) {
	type changed struct {
		id      string
		version uint64
	}
	var latest []changed
	var after uint64
	for {
		page, err := a.srv.Read(ctx, sessions, after, sessionPage, 4<<20)
		if err != nil {
			return
		}
		for _, e := range page.Rows {
			after = e.Version
			if !e.Deleted {
				latest = append(latest, changed{e.ID, e.Version})
			}
		}
		// Kept to the latest few as the pages go by.
		slices.SortFunc(latest, func(x, y changed) int { return cmp.Compare(y.version, x.version) })
		latest = latest[:min(len(latest), maxWarm)]
		if len(page.Rows) == 0 || after >= page.Head {
			break
		}
	}
	for _, s := range latest {
		if ctx.Err() != nil {
			return
		}
		_ = a.transcripts.warm(ctx, s.id)
	}
}
