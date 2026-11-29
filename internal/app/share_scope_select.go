package app

import (
	"bytes"
	"context"

	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// walkScope fixes the head on its first read, so an invite freezes a finite view.
func (a *App) walkScope(ctx context.Context, session string, visit func(uint64, *apppb.Item) error) ([]byte, uint64, error) {
	var epoch []byte
	var head uint64
	for offset := uint64(0); ; {
		if err := ctx.Err(); err != nil {
			return nil, 0, err
		}
		page, err := a.transcripts.readLog(ctx, transcript(session), offset, 256, 1<<20)
		if err != nil {
			return nil, 0, err
		}
		if epoch == nil {
			epoch = page.Epoch[:]
			head = page.Head
			if offset < page.Start {
				// Its offsets start further on.
				offset = page.Start
				continue
			}
		} else if !bytes.Equal(epoch, page.Epoch[:]) {
			return nil, 0, invalid("transcript changed; retry")
		}
		for _, b := range page.Entries {
			if offset >= head {
				break
			}
			it := &apppb.Item{}
			if err := proto.Unmarshal(b, it); err != nil {
				return nil, 0, err
			}
			if err := visit(offset, it); err != nil {
				return nil, 0, err
			}
			offset++
		}
		if offset >= head {
			return epoch, head, nil
		}
		if len(page.Entries) == 0 {
			return nil, 0, invalid("transcript changed; retry")
		}
	}
}

func (a *App) pickedItems(ctx context.Context, q *apppb.CreateInvite) ([]*apppb.Item, error) {
	list := q.GetPick().GetIds()
	if len(list) == 0 || len(list) > 512 {
		return nil, invalid("pick needs 1 to 512 messages")
	}
	wanted := map[string]bool{}
	for _, id := range list {
		if id == "" || len(id) > maxItemID || wanted[id] {
			return nil, invalid("pick names distinct messages")
		}
		wanted[id] = true
	}
	var items []*apppb.Item
	size := 0
	_, _, err := a.walkScope(ctx, q.GetSession(), func(_ uint64, it *apppb.Item) error {
		if !wanted[it.GetId()] {
			return nil
		}
		if it.GetUser() == nil && it.GetAgent() == nil {
			return invalid("pick names only messages")
		}
		size += proto.Size(it)
		if size > maxSnapshotBytes {
			return invalid("snapshot is too large")
		}
		items = append(items, it)
		delete(wanted, it.GetId())
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(wanted) > 0 {
		return nil, invalid("pick names unknown messages")
	}
	return items, nil
}

func (a *App) rangeItems(ctx context.Context, q *apppb.CreateInvite) ([]*apppb.Item, error) {
	r := q.GetRange()
	if r.GetFirst() == "" || r.GetLast() == "" || len(r.GetFirst()) > maxItemID || len(r.GetLast()) > maxItemID {
		return nil, invalid("invalid item range")
	}
	var first, last, start, end, user uint64
	var foundFirst, foundLast, foundEnd bool
	epoch, head, err := a.walkScope(ctx, q.GetSession(), func(at uint64, it *apppb.Item) error {
		if it.GetUser() != nil {
			user = at
			if foundLast && at > last && !foundEnd {
				end, foundEnd = at, true
			}
		}
		if it.GetId() == r.GetFirst() {
			first, start, foundFirst = at, user, true
		}
		if it.GetId() == r.GetLast() {
			last, foundLast = at, true
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if !foundFirst || !foundLast || last < first {
		return nil, invalid("invalid item range")
	}
	if !foundEnd {
		end = head
	}
	lo, _, found, err := a.recordedTurn(ctx, q.GetSession(), epoch, first, head)
	if err != nil {
		return nil, err
	}
	if found {
		start = lo
	}
	_, hi, found, err := a.recordedTurn(ctx, q.GetSession(), epoch, last, head)
	if err != nil {
		return nil, err
	}
	if found {
		end = min(hi, head)
	}
	var items []*apppb.Item
	size := 0
	for offset := start; offset < end; {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		page, err := a.transcripts.readLog(ctx, transcript(q.GetSession()), offset, 256, 1<<20)
		if err != nil {
			return nil, err
		}
		if !bytes.Equal(page.Epoch[:], epoch) || len(page.Entries) == 0 {
			return nil, invalid("transcript changed; retry")
		}
		for _, b := range page.Entries {
			if offset >= end {
				break
			}
			size += len(b)
			if size > maxSnapshotBytes || len(items) >= maxSnapshotItems {
				return nil, invalid("snapshot is too large")
			}
			it := &apppb.Item{}
			if err := proto.Unmarshal(b, it); err != nil {
				return nil, err
			}
			items = append(items, it)
			offset++
		}
	}
	return items, nil
}
