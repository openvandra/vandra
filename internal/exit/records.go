package exit

import (
	"context"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
	"github.com/Bowl42/vandra/internal/bridge"
	"google.golang.org/protobuf/proto"
)

// channelRecords keeps records with the caller at the other end of ch.
type channelRecords struct{ ch state.Channel }

func (c channelRecords) Keep(ctx context.Context, rec *apppb.BridgeRecord) error {
	b, err := proto.Marshal(&apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Record{Record: rec}})
	if err != nil {
		return err
	}
	return bridge.WriteChunked(ctx, c.ch, b)
}

func (c channelRecords) Recall(ctx context.Context, r *apppb.BridgeRecall) (*apppb.BridgeRecords, error) {
	b, err := proto.Marshal(&apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Recall{Recall: r}})
	if err != nil {
		return nil, err
	}
	if err := bridge.WriteChunked(ctx, c.ch, b); err != nil {
		return nil, err
	}
	if b, err = bridge.ReadChunked(ctx, c.ch, bridge.MaxRecords); err != nil {
		return nil, err
	}
	got := &apppb.BridgeRecords{}
	return got, proto.Unmarshal(b, got)
}
