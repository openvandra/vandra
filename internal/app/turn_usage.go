package app

import (
	"bytes"
	"context"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// turnUsage sums what the requests of session's turn r used: those its
// transcript holds from r's start to head, under epoch, each once by its
// item's id. nil if the transcript cannot say, as when its epoch changed.
func (a *App) turnUsage(ctx context.Context, session string, r *apppb.Turn, epoch []byte, head uint64) *apppb.TurnUsage {
	// A first turn starts before its transcript has an epoch.
	if !bytes.Equal(r.GetEpoch(), epoch) && r.GetStart() != 0 {
		return nil
	}
	sum := &apppb.TurnUsage{}
	afterCompact := false
	seen := map[string]struct{}{}
	for from := r.GetStart(); from < head; {
		page, err := a.transcripts.readLog(ctx, transcript(session), from, 256, 4<<20)
		if err == nil && from < page.Start {
			from = page.Start
			continue
		}
		if err != nil || !bytes.Equal(page.Epoch[:], epoch) || len(page.Entries) == 0 {
			return nil
		}
		for _, b := range page.Entries {
			var it apppb.Item
			if proto.Unmarshal(b, &it) != nil {
				continue
			}
			if r.GetCompaction() && it.GetCompaction() != nil {
				afterCompact = true
				sum.AfterTokens = nil
				continue
			}
			if it.GetUsage() == nil {
				continue
			}
			if _, ok := seen[it.GetId()]; ok {
				continue
			}
			seen[it.GetId()] = struct{}{}
			if afterCompact {
				u := it.GetUsage()
				if n := u.GetInput() + u.GetCacheRead() + u.GetCacheWrite(); n > 0 {
					sum.AfterTokens = &n
				}
			}
			// Priced as the turn says, when the transcript was read.
			countUsage(sum, it.GetUsage(), it.GetUsage().GetPriced())
		}
		from += uint64(len(page.Entries))
	}
	return sum
}

// markRecorded clears unrecorded on t's record once its agent has recorded
// a user message in the transcript since t started, so clients stop
// showing its prompt.
func (a *App) markRecorded(ctx context.Context, session string, t *turn) error {
	r := t.record
	// Not begun, it has no place in the transcript to look from.
	if !r.GetUnrecorded() || r.GetStartedMs() == 0 || !a.transcripts.userSince(session, r.GetEpoch(), r.GetStart()) {
		return nil
	}
	r.Unrecorded = false
	return a.srv.Update(ctx, func(tx state.Tx) error { return t.saveRecord(tx, session) })
}
