package app

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/uri"
	"github.com/openvandra/vandra/internal/apppb"
)

// A full outbox fails its oldest waiting message, not the one being
// sent, and never one it is trying to deliver.
func TestFullOutboxGivesUpItsOldestMessage(t *testing.T) {
	f, _ := newMessagingFixture(t)
	f.app.outboxLimit = 2
	now := time.Now()
	queued := func(age time.Duration) string {
		m := &apppb.Message{Id: uri.NewID().String(), Session: sidA, To: f.app.sessionURI(sidB),
			Kind: apppb.MessageKind_MESSAGE_KIND_MESSAGE, Status: apppb.MessageStatus_MESSAGE_STATUS_QUEUED,
			CreatedMs: now.Add(-age).UnixMilli(), RetryMs: now.Add(time.Hour).UnixMilli(), ExpiresMs: now.Add(time.Hour).UnixMilli()}
		if err := f.srv.Update(f.ctx, func(tx state.Tx) error { return f.app.saveMessage(tx, m) }); err != nil {
			t.Fatal(err)
		}
		f.app.mu.Lock()
		f.app.outbox[m.GetId()] = m.GetCreatedMs()
		f.app.mu.Unlock()
		return m.GetId()
	}
	trying, oldest := queued(3*time.Minute), queued(2*time.Minute)
	f.app.mu.Lock()
	f.app.delivering[trying] = struct{}{}
	f.app.mu.Unlock()
	next := &apppb.Message{Id: uri.NewID().String(), CreatedMs: now.UnixMilli()}
	release, err := f.app.makeOutboxRoom(f.ctx, next)
	if err != nil {
		t.Fatalf("a full outbox refused a message: %v", err)
	}
	// Until it is recorded, the new message is not the one to give way.
	held, cancel := context.WithTimeout(f.ctx, 4*outboxWait)
	defer cancel()
	if _, err := f.app.makeOutboxRoom(held, &apppb.Message{Id: uri.NewID().String()}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("gave up a message not yet recorded: %v", err)
	}
	release()
	f.app.mu.Lock()
	_, kept := f.app.outbox[next.GetId()]
	_, tried := f.app.outbox[trying]
	_, left := f.app.outbox[oldest]
	f.app.mu.Unlock()
	if !kept || !tried || left {
		t.Fatalf("outbox kept new %v, delivering %v, oldest %v", kept, tried, left)
	}
	if m, err := f.app.message(f.ctx, oldest); err != nil || m.GetStatus() != apppb.MessageStatus_MESSAGE_STATUS_FAILED {
		t.Fatalf("the dropped message did not fail: %v, %v", m.GetStatus(), err)
	}
}

func TestOutboxAndQueueGrowWithTheHost(t *testing.T) {
	if outboxRoomFor(0) != minOutbox || outboxRoomFor(1<<50) != hardOutbox || outboxRoomFor(64<<30) <= outboxRoomFor(8<<30) {
		t.Fatal("outbox room does not follow memory within its bounds")
	}
	small, large := queueRoomFor(0), queueRoomFor(64<<30)
	if small.bytes != minQueueBytes || large.bytes <= small.bytes || large.entries <= small.entries || queueRoomFor(1<<50).bytes != hardQueueBytes {
		t.Fatal("queue room does not follow memory within its bounds")
	}
}

// While every message in a full outbox is being tried, a new one waits
// for room rather than grow the outbox past its bound.
func TestFullOutboxBeingTriedWaits(t *testing.T) {
	f, _ := newMessagingFixture(t)
	f.app.outboxLimit = 1
	now := time.Now()
	trying := &apppb.Message{Id: "trying", Session: sidA, To: f.app.sessionURI(sidB),
		Kind: apppb.MessageKind_MESSAGE_KIND_MESSAGE, Status: apppb.MessageStatus_MESSAGE_STATUS_QUEUED,
		CreatedMs: now.UnixMilli(), RetryMs: now.Add(time.Hour).UnixMilli(), ExpiresMs: now.Add(time.Hour).UnixMilli()}
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error { return f.app.saveMessage(tx, trying) }); err != nil {
		t.Fatal(err)
	}
	f.app.mu.Lock()
	f.app.outbox["trying"] = 1
	f.app.delivering["trying"] = struct{}{}
	f.app.mu.Unlock()
	ctx, cancel := context.WithTimeout(f.ctx, 4*outboxWait)
	defer cancel()
	if _, err := f.app.makeOutboxRoom(ctx, &apppb.Message{Id: "next"}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("did not wait for room: %v", err)
	}
	f.app.mu.Lock()
	delete(f.app.outbox, "trying")
	delete(f.app.delivering, "trying")
	n := len(f.app.outbox)
	f.app.mu.Unlock()
	if n != 0 {
		t.Fatalf("outbox grew past its bound: %d", n)
	}
	if _, err := f.app.makeOutboxRoom(f.ctx, &apppb.Message{Id: "next"}); err != nil {
		t.Fatal(err)
	}
}

// A retry between a message's admission and its record leaves it in the
// outbox, to be tried again.
func TestRetryLeavesAnUnrecordedMessageQueued(t *testing.T) {
	f, _ := newMessagingFixture(t)
	m := &apppb.Message{Id: uri.NewID().String(), CreatedMs: time.Now().UnixMilli()}
	release, err := f.app.makeOutboxRoom(f.ctx, m)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	f.app.retryOutbox(f.ctx)
	f.app.mu.Lock()
	_, kept := f.app.outbox[m.GetId()]
	f.app.mu.Unlock()
	if !kept {
		t.Fatal("a retry dropped a message before it was recorded")
	}
}
