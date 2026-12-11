package app

import (
	"context"
	"time"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// lastUsedEvery is how often a token's last use is written down.
const lastUsedEvery = time.Minute

// recordTokenCall appends call to feed "token-calls", and notes t used
// now, to the minute.
func (a *App) recordTokenCall(ctx context.Context, t *apppb.Token, call *apppb.TokenCall) {
	call.Token = t.GetId()
	b, err := proto.Marshal(call)
	if err != nil {
		return
	}
	now := time.Now()
	_ = a.srv.Update(WithoutTx(ctx), func(tx state.Tx) error {
		if _, err := tx.Append(tokenCallsFeed, b); err != nil {
			return err
		}
		row, ok, err := tx.Get(tokens, t.GetId())
		if err != nil || !ok {
			return err
		}
		kept := &apppb.Token{}
		if err := proto.Unmarshal(row, kept); err != nil || now.UnixMilli()-kept.GetLastUsedMs() < lastUsedEvery.Milliseconds() {
			return err
		}
		kept.LastUsedMs = now.UnixMilli()
		return putMessage(tx, tokens, kept.GetId(), kept)
	})
}
