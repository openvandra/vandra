package app

import (
	"context"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/api"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// lastUsedEvery is how often a token's last use is written down.
const lastUsedEvery = time.Minute

// recordTokenCall appends call to feed "token-calls", and notes t used
// now, to the minute.
func (a *App) recordTokenCall(ctx context.Context, t *apppb.Token, call *apppb.TokenCall) {
	call.Token = t.GetId()
	boundTokenCall(call)
	b, err := proto.Marshal(call)
	if err != nil {
		return
	}
	now := time.Now()
	_ = a.srv.Update(WithoutTx(ctx), func(tx state.Tx) error {
		if _, err := tx.Append(tokenCallsFeed, b); err != nil {
			return err
		}
		// Self-introspection is audited, but does not count as business use
		// so health checks do not mask when the token was actually used.
		if call.GetMethod() == tokenSelfQuery {
			return nil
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

// The bounds of what a token call's record keeps, whatever the caller
// sent: a record is kept for 90 days and goes to every device.
const (
	maxCalledSession = 128
	maxCalledOutcome = 64
	maxCalledAddress = 64
)

// boundTokenCall keeps call within those bounds. Its method is one the
// catalogue declares, or "unknown": a caller names it, so a name not
// declared is not kept.
func boundTokenCall(call *apppb.TokenCall) {
	if _, ok := api.Node.Method(call.GetMethod()); !ok && call.GetMethod() != eventsFeed {
		call.Method = "unknown"
	}
	call.Session = truncate(call.GetSession(), maxCalledSession)
	call.Outcome = truncate(call.GetOutcome(), maxCalledOutcome)
	call.Address = truncate(call.GetAddress(), maxCalledAddress)
}
