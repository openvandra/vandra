package app

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// noForkGate exposes only base Agent methods so Forking is absent, and can
// fail before writing to the transcript (like model/auth/provider failures).
type noForkGate struct {
	g        *gate
	failNext atomic.Bool
}

func (n *noForkGate) Turn(ctx context.Context, s SessionRef, prompt Prompt, out Output) error {
	if n.failNext.Swap(false) {
		return errors.New("model unavailable")
	}
	return n.g.Turn(ctx, s, prompt, out)
}
func (n *noForkGate) History(ctx context.Context, limit int) ([]Past, error) {
	return n.g.History(ctx, limit)
}
func (n *noForkGate) Permissions() []*apppb.PermissionLevel { return n.g.Permissions() }
func (n *noForkGate) Transcript(s SessionRef) Transcript    { return n.g.Transcript(s) }
func (n *noForkGate) Project(b []byte) ([]*apppb.Item, error) {
	return n.g.Project(b)
}

func TestDismissUnrecordedFailedTurnWithoutFork(t *testing.T) {
	var agent *noForkGate
	f := newFixtureWith(t, func(g *gate) Agent {
		agent = &noForkGate{g: g}
		return agent
	})
	create(f)

	agent.failNext.Store(true)
	f.must("session.send", &apppb.SendMessage{SessionId: sid, Text: "continue"})
	f.waitIdle(sid)

	r := f.turn(1)
	if !r.GetUnrecorded() || r.GetOutcome().GetStatus() != apppb.TurnStatus_TURN_STATUS_FAILED {
		t.Fatalf("expected unrecorded failed turn, got %+v", r)
	}
	if f.session(sid).GetLastTurn().GetStatus() != apppb.TurnStatus_TURN_STATUS_FAILED {
		t.Fatalf("expected failed LastTurn, got %+v", f.session(sid).GetLastTurn())
	}

	// Invalid turn id is rejected.
	f.reject("invalid", "session.dismissTurn", &apppb.DismissTurn{SessionId: sid, Turn: "bad"})

	// Dismissing the failed unrecorded turn succeeds without Forking and clears LastTurn.
	f.must("session.dismissTurn", &apppb.DismissTurn{SessionId: sid, Turn: turnID(1)})
	if !f.turn(1).GetDismissed() || f.turn(1).GetRewound() {
		t.Fatalf("dismissed turn should set dismissed without rewound, got %+v", f.turn(1))
	}
	if f.session(sid).GetLastTurn() != nil {
		t.Fatalf("expected LastTurn cleared, got %+v", f.session(sid).GetLastTurn())
	}

	// Dismissing it a second time is rejected.
	f.reject("invalid", "session.dismissTurn", &apppb.DismissTurn{SessionId: sid, Turn: turnID(1)})
}

func TestDismissTurnRejectsRecordedAndBusy(t *testing.T) {
	var agent *noForkGate
	f := newFixtureWith(t, func(g *gate) Agent {
		agent = &noForkGate{g: g}
		return agent
	})
	f.agent.bind = true
	create(f)
	f.turned("ok")

	// Recorded completed turn cannot be dismissed.
	f.reject("invalid", "session.dismissTurn", &apppb.DismissTurn{SessionId: sid, Turn: turnID(1)})

	// Unrecorded failed turn followed by another running turn cannot be dismissed while busy.
	agent.failNext.Store(true)
	f.must("session.send", &apppb.SendMessage{SessionId: sid, Text: "fail"})
	f.waitIdle(sid)

	f.must("session.send", &apppb.SendMessage{SessionId: sid, Text: "running"})
	f.started("running")
	f.reject("busy", "session.dismissTurn", &apppb.DismissTurn{SessionId: sid, Turn: turnID(2)})

	f.agent.release <- nil
	f.waitIdle(sid)
	// Dismissing turn 2 leaves LastTurn intact because turn 3 succeeded after it.
	f.must("session.dismissTurn", &apppb.DismissTurn{SessionId: sid, Turn: turnID(2)})
	if !f.turn(2).GetDismissed() || f.turn(2).GetRewound() {
		t.Fatalf("failed unrecorded second turn should set dismissed without rewound, got %+v", f.turn(2))
	}
	if f.session(sid).GetLastTurn().GetStatus() != apppb.TurnStatus_TURN_STATUS_COMPLETED {
		t.Fatalf("expected LastTurn preserved from turn 3, got %+v", f.session(sid).GetLastTurn())
	}
}

func TestRewindDeleteRejectsStaleExpectedLastTurn(t *testing.T) {
	f := newFixture(t)
	f.agent.bind = true
	create(f)
	f.turned("first")

	// Turn 2 writes to the transcript and fails.
	f.must("session.send", send("fail recorded"))
	f.started("fail recorded")
	f.agent.release <- errors.New("upstream error")
	f.waitIdle(sid)
	if f.turn(2).GetOutcome().GetStatus() != apppb.TurnStatus_TURN_STATUS_FAILED {
		t.Fatalf("expected turn 2 failed, got %+v", f.turn(2))
	}

	// Another client adds turn 3 which succeeds.
	f.turned("later ok")

	// Stale client A still thinks turn 2 is the latest turn and tries to delete it.
	f.reject("conflict", "session.rewind", &apppb.RewindSession{
		SessionId:        sid,
		At:               "r1",
		Turn:             turnID(2),
		ExpectedLastTurn: turnID(2),
	})
	// Even with the up-to-date last turn id, deleting turn 2 is rejected because
	// turn 3 succeeded after it.
	f.reject("conflict", "session.rewind", &apppb.RewindSession{
		SessionId:        sid,
		At:               "r1",
		Turn:             turnID(2),
		ExpectedLastTurn: turnID(3),
	})
	// Non-failed turn cannot be deleted via expected_last_turn.
	f.reject("conflict", "session.rewind", &apppb.RewindSession{
		SessionId:        sid,
		At:               "r1",
		Turn:             turnID(3),
		ExpectedLastTurn: turnID(3),
	})
	// Invalid expected_last_turn or missing turn is rejected.
	f.reject("invalid", "session.rewind", &apppb.RewindSession{
		SessionId:        sid,
		At:               "r1",
		Turn:             turnID(2),
		ExpectedLastTurn: "bad",
	})
	f.reject("invalid", "session.rewind", &apppb.RewindSession{
		SessionId:        sid,
		At:               "r1",
		ExpectedLastTurn: turnID(3),
	})
	// Turn 3 remains intact.
	if f.turn(3).GetRewound() || f.session(sid).GetRewinds() != 0 {
		t.Fatalf("stale delete must not rewind session: rewinds=%d turn3=%+v", f.session(sid).GetRewinds(), f.turn(3))
	}

	// Turn 4 fails at the end; deleting turn 4 with a stale/wrong cut point
	// (r1 instead of r3, or empty) must be rejected so turn 3 is never discarded.
	f.must("session.send", send("fail tail"))
	f.started("fail tail")
	f.agent.release <- errors.New("upstream error")
	f.waitIdle(sid)
	f.reject("conflict", "session.rewind", &apppb.RewindSession{
		SessionId:        sid,
		At:               "r1",
		Turn:             turnID(4),
		ExpectedLastTurn: turnID(4),
	})
	f.reject("conflict", "session.rewind", &apppb.RewindSession{
		SessionId:        sid,
		At:               "",
		Turn:             turnID(4),
		ExpectedLastTurn: turnID(4),
	})
	// Deleting turn 4 with the exact cut point r3 succeeds and preserves turn 3.
	f.must("session.rewind", &apppb.RewindSession{
		SessionId:        sid,
		At:               "r3",
		Turn:             turnID(4),
		ExpectedLastTurn: turnID(4),
	})
	if !f.turn(4).GetRewound() || f.turn(3).GetRewound() {
		t.Fatalf("expected only turn 4 rewound, got turn3=%v turn4=%v", f.turn(3).GetRewound(), f.turn(4).GetRewound())
	}
}

func TestRewindDeleteRejectsEarlierFailedTurnBeforeLaterFailure(t *testing.T) {
	f := newFixture(t)
	f.agent.bind = true
	create(f)
	f.turned("first")

	// Turn 2 fails, then turn 3 also fails.
	f.must("session.send", send("fail 2"))
	f.started("fail 2")
	f.agent.release <- errors.New("upstream error 2")
	f.waitIdle(sid)

	f.must("session.send", send("fail 3"))
	f.started("fail 3")
	f.agent.release <- errors.New("upstream error 3")
	f.waitIdle(sid)

	// Deleting turn 2 must be rejected so turn 3 is not silently lost.
	f.reject("conflict", "session.rewind", &apppb.RewindSession{
		SessionId:        sid,
		At:               "r1",
		Turn:             turnID(2),
		ExpectedLastTurn: turnID(3),
	})
	if f.turn(2).GetRewound() || f.turn(3).GetRewound() || f.session(sid).GetRewinds() != 0 {
		t.Fatalf("earlier failure delete must not rewind: rewinds=%d t2=%v t3=%v",
			f.session(sid).GetRewinds(), f.turn(2).GetRewound(), f.turn(3).GetRewound())
	}
}

func TestRewindDeleteRejectsExternalWorkAfterFailedTurn(t *testing.T) {
	f := newFixture(t)
	f.agent.bind = true
	create(f)
	f.turned("first")

	// Turn 2 writes to the transcript and fails.
	f.must("session.send", send("fail recorded"))
	f.started("fail recorded")
	f.agent.release <- errors.New("upstream error")
	f.waitIdle(sid)
	if f.turn(2).GetOutcome().GetStatus() != apppb.TurnStatus_TURN_STATUS_FAILED {
		t.Fatalf("expected turn 2 failed, got %+v", f.turn(2))
	}

	// Continue the native session externally after the failed turn.
	r := SessionRef{ID: sid, Native: f.session(sid).GetNative()}
	for _, line := range [][3]string{
		{"user", "ext-u1", "external follow-up"},
		{"agent", "ext-a1", "external reply"},
	} {
		if err := f.agent.write(r, line[0], line[1], line[2]); err != nil {
			t.Fatal(err)
		}
	}

	// Even before the background turn scanner creates an external x... record,
	// deleting turn 2 must be rejected so the external reply is not dropped.
	f.reject("conflict", "session.rewind", &apppb.RewindSession{
		SessionId:        sid,
		At:               "r1",
		Turn:             turnID(2),
		ExpectedLastTurn: turnID(2),
	})

	// After the turn scanner records the external x... turn, it is still rejected.
	var external *apppb.Turn
	for deadline := time.Now().Add(5 * time.Second); external == nil; {
		f.items(sid)
		f.app.pokeScan()
		for _, b := range f.rows(turnsOf(sid)) {
			tr := &apppb.Turn{}
			if err := proto.Unmarshal(b, tr); err != nil {
				t.Fatal(err)
			}
			if tr.GetExternal() {
				external = tr
				break
			}
		}
		if external == nil && time.Now().After(deadline) {
			t.Fatal("external turn was not scanned")
		}
		time.Sleep(10 * time.Millisecond)
	}
	f.reject("conflict", "session.rewind", &apppb.RewindSession{
		SessionId:        sid,
		At:               "r1",
		Turn:             turnID(2),
		ExpectedLastTurn: turnID(2),
	})
	if f.session(sid).GetRewinds() != 0 {
		t.Fatalf("external reply rewind must not commit: rewinds=%d", f.session(sid).GetRewinds())
	}
	if !strings.Contains(strings.Join(f.items(sid), "\n"), "external reply") {
		t.Fatalf("external reply lost: %v", f.items(sid))
	}
}

func TestRewindDeleteRejectsTrailingToolCallBeforeFailedTurn(t *testing.T) {
	f := newFixture(t)
	f.agent.bind = true
	create(f)
	f.turned("first")

	// Append a tool call after the first turn's agent message so the item
	// immediately preceding the failed turn is not an agent message.
	r := SessionRef{ID: sid, Native: f.session(sid).GetNative()}
	if err := f.agent.write(r, "link", "tc1", `{"url":"https://example.com"}`); err != nil {
		t.Fatal(err)
	}

	f.must("session.send", send("fail after tool"))
	f.started("fail after tool")
	f.agent.release <- errors.New("upstream error")
	f.waitIdle(sid)
	if f.turn(2).GetOutcome().GetStatus() != apppb.TurnStatus_TURN_STATUS_FAILED {
		t.Fatalf("expected turn 2 failed, got %+v", f.turn(2))
	}

	// Cutting at r1 would discard the trailing tool call tc1, so delete must reject it.
	f.reject("conflict", "session.rewind", &apppb.RewindSession{
		SessionId:        sid,
		At:               "r1",
		Turn:             turnID(2),
		ExpectedLastTurn: turnID(2),
	})
	if f.turn(2).GetRewound() || f.session(sid).GetRewinds() != 0 {
		t.Fatalf("rewind must not discard trailing tool call: rewinds=%d t2=%v",
			f.session(sid).GetRewinds(), f.turn(2).GetRewound())
	}
}

type unrecordedRetryCaller struct {
	*caller
	failUnrecorded atomic.Bool
}

func (u *unrecordedRetryCaller) Turn(ctx context.Context, s SessionRef, p Prompt, out Output) error {
	if u.failUnrecorded.Load() && s.ID == sidB {
		return errors.New("503 Service Unavailable: no capacity right now")
	}
	return u.caller.Turn(ctx, s, p, out)
}

func TestDismissTurnDropsPendingRetryAndSettlesAsk(t *testing.T) {
	var c *unrecordedRetryCaller
	f := newFixtureWith(t, func(g *gate) Agent {
		c = &unrecordedRetryCaller{caller: &caller{gate: g, hold: make(chan struct{})}}
		return c
	}, func(a *App) {
		a.retryDelays = []time.Duration{time.Hour}
	})
	for _, id := range []string{sidA, sidB} {
		f.must("session.create", &apppb.CreateSession{Agent: "gate", Id: id, Title: "title " + id[:1], Cwd: t.TempDir()})
	}

	c.failUnrecorded.Store(true)
	if got := f.askB("check build", 0); got["status"] != "working" {
		t.Fatalf("ask: %v", got)
	}
	f.waitIdle(sidB)
	c.failUnrecorded.Store(false)

	if len(f.session(sidB).GetRetry().GetMessages()) != 1 {
		t.Fatalf("expected scheduled retry carrying the ask, got %+v", f.session(sidB).GetRetry())
	}
	r := loadTurnMust(t, f, sidB, turnID(1))
	if !r.GetUnrecorded() || r.GetOutcome().GetStatus() != apppb.TurnStatus_TURN_STATUS_FAILED {
		t.Fatalf("expected unrecorded failed turn, got %+v", r)
	}

	f.must("session.dismissTurn", &apppb.DismissTurn{SessionId: sidB, Turn: turnID(1)})
	if s := f.session(sidB); s.GetRetry() != nil || s.GetLastTurn() != nil {
		t.Fatalf("expected retry and LastTurn cleared, got retry=%+v lastTurn=%+v", s.GetRetry(), s.GetLastTurn())
	}
	deadline := time.Now().Add(5 * time.Second)
	for askStatus(f, "check build") != apppb.MessageStatus_MESSAGE_STATUS_FAILED && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if got := askStatus(f, "check build"); got != apppb.MessageStatus_MESSAGE_STATUS_FAILED {
		t.Fatalf("expected carried ask settled as failed, got %v", got)
	}
}

func TestDismissTurnExpectedLastTurnRejectsStaleAndExternalWork(t *testing.T) {
	var agent *noForkGate
	f := newFixtureWith(t, func(g *gate) Agent {
		agent = &noForkGate{g: g}
		return agent
	})
	f.agent.bind = true
	create(f)
	f.turned("first")

	// Turn 2 fails without recording to the transcript.
	agent.failNext.Store(true)
	f.must("session.send", &apppb.SendMessage{SessionId: sid, Text: "fail unrecorded"})
	f.waitIdle(sid)

	// Invalid expected_last_turn is rejected.
	f.reject("invalid", "session.dismissTurn", &apppb.DismissTurn{
		SessionId:        sid,
		Turn:             turnID(2),
		ExpectedLastTurn: "bad",
	})

	// External continuation after turn 2 causes guarded retry/edit dismissal to conflict.
	r := SessionRef{ID: sid, Native: f.session(sid).GetNative()}
	if err := f.agent.write(r, "user", "ext-u1", "external prompt"); err != nil {
		t.Fatal(err)
	}
	f.reject("conflict", "session.dismissTurn", &apppb.DismissTurn{
		SessionId:        sid,
		Turn:             turnID(2),
		ExpectedLastTurn: turnID(2),
	})
	if f.turn(2).GetDismissed() {
		t.Fatalf("guarded dismiss must not dismiss after external continuation")
	}

	// Turn 3 succeeds; turn 4 fails unrecorded; turn 5 succeeds.
	f.turned("turn 3")
	agent.failNext.Store(true)
	f.must("session.send", &apppb.SendMessage{SessionId: sid, Text: "fail 4"})
	f.waitIdle(sid)
	f.turned("turn 5")

	// Guarded retry/edit dismissal of turn 4 is rejected because turn 5 followed.
	f.reject("conflict", "session.dismissTurn", &apppb.DismissTurn{
		SessionId:        sid,
		Turn:             turnID(4),
		ExpectedLastTurn: turnID(4),
	})
	if f.turn(4).GetDismissed() {
		t.Fatalf("guarded dismiss must reject stale turn 4")
	}

	// Turn 6 fails unrecorded at the very end; guarded dismiss succeeds.
	agent.failNext.Store(true)
	f.must("session.send", &apppb.SendMessage{SessionId: sid, Text: "fail 6"})
	f.waitIdle(sid)
	f.must("session.dismissTurn", &apppb.DismissTurn{
		SessionId:        sid,
		Turn:             turnID(6),
		ExpectedLastTurn: turnID(6),
	})
	if !f.turn(6).GetDismissed() {
		t.Fatalf("expected latest unrecorded failed turn 6 dismissed")
	}
}

func loadTurnMust(t *testing.T, f *fixture, sessionID, id string) *apppb.Turn {
	t.Helper()
	b, ok := f.rows(turnsOf(sessionID))[id]
	if !ok {
		t.Fatalf("turn %s/%s not found", sessionID, id)
	}
	r := &apppb.Turn{}
	if err := proto.Unmarshal(b, r); err != nil {
		t.Fatal(err)
	}
	return r
}
