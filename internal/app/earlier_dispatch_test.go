package app

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/apppb"
)

type lateHold struct {
	*gate
	refuse   atomic.Bool
	evidence string
	attempts atomic.Int32
}

func (h *lateHold) Held(context.Context, SessionRef) (bool, error) {
	if h.attempts.Load() > 0 && h.refuse.Load() {
		return false, ErrEarlierWork
	}
	return false, nil
}

func (h *lateHold) Turn(ctx context.Context, r SessionRef, p Prompt, out Output) error {
	h.attempts.Add(1)
	if h.refuse.Load() {
		switch h.evidence {
		case "submitted":
			out.Submitted()
		case "receipt":
			if err := out.(ReceiptRecorder).Receipt("0123456789abcdef"); err != nil {
				return err
			}
		}
		return ErrEarlierWork
	}
	return h.gate.Turn(ctx, r, p, out)
}

func TestEarlierDispatchLateRefusal(t *testing.T) {
	for _, evidence := range []string{"not sent", "submitted", "receipt"} {
		t.Run(evidence, func(t *testing.T) {
			submitted := evidence != "not sent"
			h := &lateHold{evidence: evidence}
			h.refuse.Store(true)
			f := newFixtureWith(t, func(g *gate) Agent { h.gate = g; return h }, func(a *App) {
				a.workWait, a.workPoll = 100*time.Millisecond, time.Millisecond
			})
			create(f)
			f.must("session.send", &apppb.SendMessage{SessionId: sid, Text: "first", SentId: sentFirst})
			f.eventually("dispatch attempted", func() bool { return h.attempts.Load() != 0 })
			if !submitted {
				f.must("session.send", &apppb.SendMessage{SessionId: sid, Text: "second", SentId: sentNext})
			}
			f.eventually("bounded failure", func() bool {
				return f.session(sid).GetLastTurn().GetCode() == "earlier_work" && !f.queueIndex(sid).WaitingForEarlierWork
			})
			q := f.queue(sid)
			if submitted {
				if len(q) != 0 || h.attempts.Load() != 1 {
					t.Fatal("replayed a possibly submitted message")
				}
				return
			}
			if !f.queueIndex(sid).Paused || len(q) != 2 || q[0].Id != 1 || q[0].SentId != sentFirst || q[1].SentId != sentNext {
				t.Fatalf("lost the original queue entry or ordering: %v", q)
			}
			receipt := f.sentMessages()[0]
			if receipt.State != apppb.SentMessage_STATE_QUEUED || receipt.Turn != "" || receipt.Sender != q[0].Sender || receipt.SentId != sentFirst {
				t.Fatalf("stale sent state: %v", receipt)
			}
			h.refuse.Store(false)
			f.must("queue.remove", &apppb.Unqueue{SessionId: sid, Id: 1, Run: true})
			f.started("first")
			f.agent.release <- nil
			f.started("second")
			f.agent.release <- nil
			f.waitIdle(sid)
			if f.agent.replies.Load() != 2 || len(f.queue(sid)) != 0 || f.sentMessages()[0].State != apppb.SentMessage_STATE_STARTED {
				t.Fatal("expected exactly one delivery per entry")
			}
		})
	}
}
