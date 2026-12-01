package app

import (
	"context"
	"errors"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// providerCleaner returns the source revision in the same transaction as
// conditional removal, so a shared publication can supersede its tombstone.
type providerCleaner struct{ a *App }

func (q providerCleaner) Query(ctx context.Context, _ keywire.Peer, args []byte) ([]byte, error) {
	m := new(apppb.DeleteProvider)
	if err := proto.Unmarshal(args, m); err != nil {
		return nil, invalid("malformed payload")
	}
	out := new(apppb.ProviderCleanup)
	err := q.a.srv.Update(ctx, func(tx state.Tx) error {
		p, err := loadProvider(tx, m.GetId())
		if err != nil {
			return err
		}
		if err := q.a.deleteProvider(tx, m); err != nil {
			return err
		}
		out.FloorMs = p.GetUpdatedMs()
		r, err := loadRemoved(tx, m.GetId())
		if err != nil {
			return err
		}
		out.FloorMs = max(out.FloorMs, r.GetAtMs())
		return nil
	})
	var rejected *state.Rejection
	if errors.As(err, &rejected) {
		out.Message = rejected.Message
	} else if err != nil {
		return nil, err
	} else {
		out.Accepted = true
	}
	return proto.Marshal(out)
}
