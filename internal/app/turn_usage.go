package app

import (
	"bytes"
	"context"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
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
		for i, b := range page.Entries {
			if from+uint64(i) >= head {
				break
			}
			var it apppb.Item
			if proto.Unmarshal(b, &it) != nil || it.GetUsage() == nil {
				continue
			}
			if _, ok := seen[it.GetId()]; ok {
				continue
			}
			seen[it.GetId()] = struct{}{}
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
	// Token steering can save the same record while the agent publishes.
	return a.srv.Update(ctx, func(tx state.Tx) error {
		r.Unrecorded = false
		return t.saveRecord(tx, session)
	})
}
