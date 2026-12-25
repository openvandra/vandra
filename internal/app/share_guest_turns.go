package app

import (
	"cmp"
	"context"
	"slices"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// maxGuestTurns bounds the turns a guest is told of: the latest.
const maxGuestTurns = 1024

// guestTurns are the records of the turns within g's scope, as a guest
// reads them: at the offsets of the transcript it reads, and only where
// and how each ran, ended and what it used. A fixed copy has none.
func (a *App) guestTurns(ctx context.Context, g *apppb.Grant) ([]state.Row, error) {
	if g.GetScope().GetSnapshot() != "" {
		return nil, nil
	}
	start := uint64(0)
	if anchor := g.GetScope().GetFrom(); anchor != "" {
		var err error
		if start, _, err = a.fromOffset(ctx, g.GetSession(), anchor); err != nil {
			return nil, err
		}
	}
	manage := g.GetLevel() == apppb.ShareLevel_SHARE_LEVEL_MANAGE
	var shown []*apppb.Turn
	for after := uint64(0); ; {
		page, err := a.srv.Read(ctx, turnsOf(g.GetSession()), after, 256, 4<<20)
		if err != nil {
			return nil, err
		}
		for _, e := range page.Rows {
			after = e.Version
			r := &apppb.Turn{}
			if e.Deleted || proto.Unmarshal(e.Data, r) != nil || r.GetStart() < start {
				continue
			}
			shown = append(shown, guestTurn(r, start, manage))
		}
		if !page.More {
			break
		}
	}
	slices.SortFunc(shown, func(x, y *apppb.Turn) int { return cmp.Compare(x.GetStart(), y.GetStart()) })
	shown = shown[max(0, len(shown)-maxGuestTurns):]
	rows := make([]state.Row, 0, len(shown))
	for _, r := range shown {
		b, err := proto.Marshal(r)
		if err != nil {
			return nil, err
		}
		rows = append(rows, state.Row{ID: r.GetId(), Data: b})
	}
	return rows, nil
}

// guestTurn is what a guest is told of r, at offsets from start: not what
// started it, nor who, nor why it failed. For a MANAGE guest's running turn,
// its starting provider/model/effort are projected so mid-turn edits distinguish
// the active turn from the next turn without leaking other fields.
func guestTurn(r *apppb.Turn, start uint64, manage bool) *apppb.Turn {
	out := &apppb.Turn{
		Id: r.GetId(), StartedMs: r.GetStartedMs(), EndedMs: r.GetEndedMs(), Epoch: r.GetEpoch(),
		Start: r.GetStart() - start, Usage: r.GetUsage(),
		Woken: r.GetWoken(), External: r.GetExternal(), Compaction: r.GetCompaction(),
	}
	if manage && r.GetOutcome() == nil {
		out.Provider = r.Provider
		out.Model = r.Model
		out.Effort = r.Effort
	}
	priceOf(r).record(out)
	if r.End != nil {
		end := r.GetEnd() - min(start, r.GetEnd())
		out.End = &end
	}
	if o := r.GetOutcome(); o != nil {
		out.Outcome = &apppb.TurnOutcome{Status: o.GetStatus()}
	}
	return out
}
