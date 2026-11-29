package app

import (
	"bytes"
	"context"

	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// recordedTurn finds native coordinates recorded by this Node; unbound history
// falls back to the user-message boundaries in the projected transcript.
func (a *App) recordedTurn(ctx context.Context, session string, epoch []byte, offset, head uint64) (uint64, uint64, bool, error) {
	for after := uint64(0); ; {
		page, err := a.srv.Read(ctx, turnsOf(session), after, 256, 1<<20)
		if err != nil {
			return 0, 0, false, err
		}
		for _, e := range page.Rows {
			after = e.Version
			if e.Deleted {
				continue
			}
			r := &apppb.Turn{}
			if err := proto.Unmarshal(e.Data, r); err != nil {
				return 0, 0, false, err
			}
			if !bytes.Equal(r.GetEpoch(), epoch) {
				continue
			}
			end := head
			if r.End != nil {
				end = r.GetEnd()
			}
			if r.GetStart() <= offset && offset < end {
				return r.GetStart(), end, true, nil
			}
		}
		if !page.More {
			return 0, 0, false, nil
		}
	}
}
