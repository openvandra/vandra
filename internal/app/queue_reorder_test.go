package app

import (
	"testing"

	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func TestQueuedMessagesRunInTheNewOrder(t *testing.T) {
	f := newFixture(t)
	create(f)
	f.must("session.send", send("one"))
	f.started("one")
	for _, text := range []string{"two", "three", "four"} {
		f.must("session.send", send(text))
	}
	q := f.queue(sid)
	f.must("queue.reorder", &apppb.ReorderQueue{SessionId: sid, Ids: []int64{q[2].GetId(), q[0].GetId(), q[1].GetId()}})
	got := f.queue(sid)
	for i, old := range []int{2, 0, 1} {
		if !proto.Equal(got[i], q[old]) {
			t.Fatalf("message %d: %v, want %v", i, got[i], q[old])
		}
	}
	for _, text := range []string{"four", "two", "three"} {
		f.agent.release <- nil
		f.started(text)
	}
	f.agent.release <- nil
	f.waitIdle(sid)
	f.must("queue.reorder", &apppb.ReorderQueue{SessionId: sid})
}

func TestQueueReordersRejectOtherSessionsAndIncompleteOrders(t *testing.T) {
	f := newFixture(t)
	create(f)
	f.must("session.send", send("one"))
	f.started("one")
	f.must("session.send", send("two"))
	f.must("session.send", send("three"))
	const other = "otheraaaaaaaaaaaaaaaaaaaaa"
	f.must("session.create", &apppb.CreateSession{Agent: "gate", Id: other, Cwd: t.TempDir()})
	s := f.session(sid)
	a, b := f.queue(sid)[0].GetId(), f.queue(sid)[1].GetId()
	for name, c := range map[string]struct {
		m    *apppb.ReorderQueue
		code string
	}{
		"missing":         {&apppb.ReorderQueue{SessionId: sid, Ids: []int64{a}}, "invalid"},
		"extra":           {&apppb.ReorderQueue{SessionId: sid, Ids: []int64{a, b, b + 1}}, "invalid"},
		"duplicate":       {&apppb.ReorderQueue{SessionId: sid, Ids: []int64{a, a}}, "invalid"},
		"unknown":         {&apppb.ReorderQueue{SessionId: sid, Ids: []int64{a, b + 1}}, "invalid"},
		"empty":           {&apppb.ReorderQueue{SessionId: sid}, "invalid"},
		"too many":        {&apppb.ReorderQueue{SessionId: sid, Ids: make([]int64, testQueueRoom.entries+1)}, "invalid"},
		"other session":   {&apppb.ReorderQueue{SessionId: other, Ids: []int64{b, a}}, "invalid"},
		"missing session": {&apppb.ReorderQueue{SessionId: "missing", Ids: []int64{b, a}}, "not_found"},
	} {
		t.Run(name, func(t *testing.T) {
			f.reject(c.code, "queue.reorder", c.m)
			if got := f.session(sid); !proto.Equal(got, s) {
				t.Fatalf("session changed after rejection: %v", got)
			}
			if got := f.queue(other); len(got) != 0 {
				t.Fatalf("other session's queue %v", got)
			}
		})
	}
	f.agent.release <- nil
	f.started("two")
	f.reject("invalid", "queue.reorder", &apppb.ReorderQueue{SessionId: sid, Ids: []int64{b, a}})
	// Even the right length cannot include the message already dequeued.
	f.reject("invalid", "queue.reorder", &apppb.ReorderQueue{SessionId: sid, Ids: []int64{a}})
	if q := queueOf(f.queue(sid)); q != "three" {
		t.Fatalf("queue after stale reorder %q", q)
	}
}
