package app

import (
	"context"
	"time"

	"github.com/openvandra/vandra/internal/apppb"
)

const (
	// Each message waiting for its Node keeps up to 64 KiB on disk: the
	// outbox holds a message per 4 MiB of the host's memory, within these.
	minOutbox  = 1000
	hardOutbox = 16384
)

func outboxRoomFor(memory uint64) int {
	return int(min(hardOutbox, max(minOutbox, memory/(4<<20))))
}

// outboxWait is how often a full outbox whose every message is being
// tried looks again for room.
const outboxWait = 50 * time.Millisecond

// makeOutboxRoom puts m in the outbox, held from being given up until
// release, once it is recorded and first tried; release is nil if m was
// in the outbox already. A full outbox gives up its oldest message not
// being tried or held, which fails, rather than refuse m; while every
// message is, m waits for one to finish.
func (a *App) makeOutboxRoom(ctx context.Context, m *apppb.Message) (release func(), err error) {
	room := outboxRoomFor(a.slots.memory)
	if a.outboxLimit > 0 {
		room = a.outboxLimit
	}
	for {
		a.mu.Lock()
		if _, ok := a.outbox[m.GetId()]; ok {
			// Sent again: it holds its place already.
			a.mu.Unlock()
			return nil, nil
		}
		if len(a.outbox) < room {
			id := m.GetId()
			a.outbox[id] = m.GetCreatedMs()
			a.delivering[id] = struct{}{}
			a.mu.Unlock()
			return func() {
				a.mu.Lock()
				delete(a.delivering, id)
				a.mu.Unlock()
			}, nil
		}
		oldest := ""
		var at int64
		for id, created := range a.outbox {
			if _, busy := a.delivering[id]; !busy && (oldest == "" || created < at) {
				oldest, at = id, created
			}
		}
		if oldest != "" {
			// Held as being tried, so no delivery takes it meanwhile.
			a.delivering[oldest] = struct{}{}
		}
		a.mu.Unlock()
		if oldest == "" {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(outboxWait):
			}
			continue
		}
		_, err := a.conclude(ctx, oldest, apppb.MessageStatus_MESSAGE_STATUS_FAILED, "newer messages took its place while its Node could not be reached")
		a.mu.Lock()
		delete(a.delivering, oldest)
		a.mu.Unlock()
		if err != nil {
			return nil, err
		}
	}
}
