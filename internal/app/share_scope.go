package app

import (
	"bytes"
	"context"

	keywire "github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func (a *App) inviteScope(ctx context.Context, q *apppb.CreateInvite, id string) (*apppb.ShareScope, map[string][]byte, error) {
	if q.GetWhole() != nil {
		return &apppb.ShareScope{Kind: &apppb.ShareScope_Whole{Whole: &apppb.Whole{}}}, nil, nil
	}
	if from, ok := q.GetScope().(*apppb.CreateInvite_From); ok {
		if from.From == "" || len(from.From) > maxItemID {
			return nil, nil, invalid("from must name a user message")
		}
		if _, _, err := a.fromOffset(ctx, q.GetSession(), from.From); err != nil {
			return nil, nil, invalid("from must name a user message")
		}
		return &apppb.ShareScope{Kind: &apppb.ShareScope_From{From: from.From}}, nil, nil
	}
	var picked []*apppb.Item
	var err error
	switch q.GetScope().(type) {
	case *apppb.CreateInvite_Range:
		picked, err = a.rangeItems(ctx, q)
	case *apppb.CreateInvite_Pick:
		picked, err = a.pickedItems(ctx, q)
	default:
		return nil, nil, invalid("scope is required")
	}
	if err != nil {
		return nil, nil, err
	}
	snapshot := "snapshot/" + id
	blobs := map[string][]byte{}
	total := 0
	for _, it := range picked {
		for _, im := range images(it) {
			if im.GetBlob() == "" {
				continue
			}
			name := im.GetBlob()
			data, ok, err := a.ReadBlob(ctx, keywire.Peer{}, name, nil)
			if err != nil {
				return nil, nil, err
			}
			if !ok {
				return nil, nil, invalid("snapshot image is unavailable")
			}
			total += len(data)
			if total > maxSnapshotBytes {
				return nil, nil, invalid("snapshot is too large")
			}
			blobs[snapshot+"/"+name] = data
		}
	}
	data, err := proto.Marshal(&apppb.Items{Items: picked})
	if err != nil {
		return nil, nil, err
	}
	if total+len(data) > maxSnapshotBytes {
		return nil, nil, invalid("snapshot is too large")
	}
	blobs[snapshot] = data
	return &apppb.ShareScope{Kind: &apppb.ShareScope_Snapshot{Snapshot: snapshot}}, blobs, nil
}

// fromOffset streams the index search, keeping memory independent of transcript size.
func (a *App) fromOffset(ctx context.Context, session, anchor string) (uint64, []byte, error) {
	var epoch []byte
	for offset := uint64(0); ; {
		if err := ctx.Err(); err != nil {
			return 0, nil, err
		}
		page, err := a.transcripts.readLog(ctx, transcript(session), offset, 256, 1<<20)
		if err != nil {
			return 0, nil, err
		}
		if epoch != nil && !bytes.Equal(epoch, page.Epoch[:]) {
			return 0, nil, forbidden()
		}
		if epoch == nil && offset < page.Start {
			// Its offsets start further on.
			epoch, offset = page.Epoch[:], page.Start
			continue
		}
		epoch = page.Epoch[:]
		for i, b := range page.Entries {
			it := &apppb.Item{}
			if err := proto.Unmarshal(b, it); err != nil {
				return 0, nil, err
			}
			if it.GetId() == anchor && it.GetUser() != nil {
				at := offset + uint64(i)
				lo, _, found, err := a.recordedTurn(ctx, session, epoch, at, page.Head)
				if err != nil {
					return 0, nil, err
				}
				if found {
					at = lo
				}
				return at, epoch, nil
			}
		}
		offset += uint64(len(page.Entries))
		if offset >= page.Head || len(page.Entries) == 0 {
			return 0, nil, forbidden()
		}
	}
}

func pageItems(items []*apppb.Item, epoch []byte, from uint64, limit, maxBytes int) (state.LogPage, error) {
	p := state.LogPage{Epoch: epoch16(epoch), Head: uint64(len(items))}
	if from > p.Head {
		return p, nil
	}
	size := 0
	for _, it := range items[from:] {
		b, err := proto.Marshal(it)
		if err != nil {
			return p, err
		}
		if len(p.Entries) >= limit || len(p.Entries) > 0 && size+len(b) > maxBytes {
			break
		}
		p.Entries = append(p.Entries, b)
		size += len(b)
	}
	return p, nil
}
