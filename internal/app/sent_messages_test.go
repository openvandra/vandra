package app

import (
	"fmt"
	"testing"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/uri"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func (f *fixture) sentMessages() []*apppb.SentMessage {
	f.t.Helper()
	// The agent can receive a steer before the transaction recording it
	// commits. Read in the next transaction to see its outcome.
	return f.queueIndex(sid).GetSent()
}

func TestSentOutcomesSurviveUnobservedRemoteQueueChanges(t *testing.T) {
	for _, steer := range []bool{false, true} {
		name := "removed"
		if steer {
			name = "edited and steered"
		}
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			create(f)
			f.must("session.send", &apppb.SendMessage{SessionId: sid, Text: "running", SentId: sentFirst})
			f.started("running")
			f.must("session.send", &apppb.SendMessage{SessionId: sid, Text: "original", SentId: sentNext})

			// The sender is away. A different member acts before it ever
			// mirrors the entry; queue ids belong to the Node, not a device.
			remote := func(name string, message proto.Message) {
				t.Helper()
				payload, err := proto.Marshal(message)
				if err != nil {
					t.Fatal(err)
				}
				err = f.srv.Update(f.ctx, func(tx state.Tx) error {
					return f.app.commands()[name](f.ctx, state.Call{Tx: tx, Payload: payload, Peer: keywire.Peer{Role: keywire.RoleMember, Key: keywire.Key{2}}})
				})
				if err != nil {
					t.Fatal(err)
				}
			}
			if steer {
				remote("queue.edit", &apppb.EditQueued{SessionId: sid, Id: 2, Text: "edited remotely"})
			}
			remote("queue.remove", &apppb.Unqueue{SessionId: sid, Id: 2, Run: steer})
			if steer {
				f.steered("edited remotely")
				f.eventually("steer acknowledged", func() bool {
					return f.sentMessages()[1].GetState() == apppb.SentMessage_STATE_STEERED
				})
			}

			// A fresh snapshot alone contains the outcome: no observation
			// of queued/steering entries or their disappearance is needed.
			got := f.sentMessages()
			want := &apppb.SentMessage{SentId: sentNext, Sender: (keywire.Key{}).String(), State: apppb.SentMessage_STATE_REMOVED}
			if steer {
				want.State, want.Turn = apppb.SentMessage_STATE_STEERED, turnID(1)
			}
			if len(got) != 2 || !proto.Equal(got[1], want) {
				t.Fatalf("sent outcomes %v, want %v", got, want)
			}
			if q := f.queue(sid); len(q) != 0 {
				t.Fatalf("queue %v", q)
			}
			f.agent.release <- nil
			f.waitIdle(sid)
			if got := f.sentMessages(); !proto.Equal(got[1], want) {
				t.Fatalf("ended turn changed outcome: %v", got)
			}
		})
	}
}

func TestSentOutcomesBoundHistoryAndFollowStartingAndCompaction(t *testing.T) {
	f, g := newCompactFixture(t)
	// With the worker stopped, exercise admission/removal in transactions
	// without running 65 agent turns.
	f.stop()
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		q, err := loadQueue(tx, sid)
		if err != nil {
			return err
		}
		for i := 0; i < 65; i++ {
			m := &apppb.QueuedMessage{Text: "queued", SentId: fmt.Sprint(i), Sender: (keywire.Key{}).String()}
			if err := q.add(m, false, false, testQueueRoom); err != nil {
				return err
			}
			if err := q.remove(m); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	got := f.sentMessages()
	if len(got) != 64 || got[0].GetSentId() != "1" || got[63].GetState() != apppb.SentMessage_STATE_REMOVED {
		t.Fatalf("history %v", got)
	}
	f.must("session.send", &apppb.SendMessage{SessionId: sid, Text: "cancel", SentId: sentFirst})
	f.must("turn.cancel", &apppb.CancelTurn{SessionId: sid})
	if got := f.sentMessages(); got[63].GetState() != apppb.SentMessage_STATE_REMOVED {
		t.Fatalf("cancelled starting: %v", got)
	}
	f.start()
	f.must("session.send", &apppb.SendMessage{SessionId: sid, Text: "/compact", SentId: sentNext})
	f.started("compact")
	if got := f.sentMessages(); got[63].GetState() != apppb.SentMessage_STATE_STARTED || got[63].GetTurn() != turnID(1) {
		t.Fatalf("started: %v", got)
	}
	g.release <- nil
	f.waitIdle(sid)
	if got := f.sentMessages(); got[63].GetState() != apppb.SentMessage_STATE_COMPACTED || got[63].GetTurn() != turnID(1) {
		t.Fatalf("compacted: %v", got)
	}
}

func TestSentOutcomesIsolateDevicesWithCollidingIdsAndHeavyTraffic(t *testing.T) {
	f := newFixture(t)
	create(f)
	f.must("session.send", send("running"))
	f.started("running")
	a, b := peerOf(1, keywire.RoleMember), peerOf(2, keywire.RoleMember)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(f.doAs(a, "session.send", &apppb.SendMessage{SessionId: sid, Text: "background", SentId: sentNext}))
	// B deliberately collides with A's id, then sends/removes another 64.
	// Neither B's removal nor its history bound can settle or evict A.
	for i := 0; i < 65; i++ {
		id := uri.ID{byte(i)}.String()
		if i == 0 {
			id = sentNext
		}
		must(f.doAs(b, "session.send", &apppb.SendMessage{SessionId: sid, Text: "other device", SentId: id}))
		must(f.doAs(b, "queue.remove", &apppb.Unqueue{SessionId: sid, Id: int64(i + 3)}))
		if i == 0 {
			got := f.sentMessages()
			if len(got) != 2 || got[0].GetSender() != a.Key.String() || got[0].GetState() != apppb.SentMessage_STATE_QUEUED || got[1].GetState() != apppb.SentMessage_STATE_REMOVED {
				t.Fatalf("colliding ids shared an outcome: %v", got)
			}
			must(f.doAs(b, "queue.remove", &apppb.Unqueue{SessionId: sid, Id: 2}))
		}
	}
	got := f.sentMessages()
	var retained *apppb.SentMessage
	for _, m := range got {
		if m.GetSender() == a.Key.String() {
			retained = m
		}
	}
	if len(got) != 65 || retained.GetSentId() != sentNext || retained.GetState() != apppb.SentMessage_STATE_REMOVED {
		t.Fatalf("other device evicted background outcome: %v", got)
	}
	f.agent.release <- nil
	f.waitIdle(sid)
}

func TestSentOutcomeSenderLimitEvictsLeastRecentlyActive(t *testing.T) {
	q := &sessionQueue{index: &apppb.QueueIndex{}}
	for i := 0; i < maxSentSenders; i++ {
		q.sent(fmt.Sprint(i), sentFirst, apppb.SentMessage_STATE_QUEUED, "")
		q.sent(fmt.Sprint(i), sentNext, apppb.SentMessage_STATE_REMOVED, "")
	}
	// Refresh the oldest sender, so sender 1 is now least recently active.
	q.sent("0", sentFirst, apppb.SentMessage_STATE_REMOVED, "")
	q.sent("new", sentFirst, apppb.SentMessage_STATE_QUEUED, "")
	counts := map[string]int{}
	for _, m := range q.index.GetSent() {
		counts[m.GetSender()]++
	}
	if len(counts) != maxSentSenders || counts["0"] != 2 || counts["1"] != 0 || counts["new"] != 1 {
		t.Fatalf("sender history %v", counts)
	}
}
