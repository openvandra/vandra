package app

import (
	"bytes"
	"os"
	"testing"

	keywire "github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// turn returns session sid's n-th turn record, or nil.
func (f *fixture) turn(n int64) *apppb.Turn {
	f.t.Helper()
	b, ok := f.rows(turnsOf(sid))[turnID(n)]
	if !ok {
		return nil
	}
	r := &apppb.Turn{}
	if err := proto.Unmarshal(b, r); err != nil {
		f.t.Fatal(err)
	}
	return r
}

func (f *fixture) epoch() []byte {
	f.t.Helper()
	page, err := f.app.transcripts.ReadLog(f.ctx, keywire.Peer{}, transcript(sid), 0, 0, 0)
	if err != nil {
		f.t.Fatal(err)
	}
	return page.Epoch[:]
}

// span renders a turn record as "start-end:status".
func span(r *apppb.Turn) string {
	end := "?"
	if r.End != nil {
		end = string(rune('0' + r.GetEnd()))
	}
	return string(rune('0'+r.GetStart())) + "-" + end + ":" + r.GetOutcome().GetStatus().String()
}

func TestTurnsMarkTheirPlaceInTheTranscript(t *testing.T) {
	f := newFixture(t)
	create(f)
	f.must("session.send", send("hello"))
	f.started("hello")
	if r := f.turn(1); r == nil || span(r) != "0-?:TURN_STATUS_UNSPECIFIED" || r.GetStartedMs() == 0 || r.GetOutcome() != nil {
		t.Fatalf("running turn %v", r)
	}
	f.agent.release <- nil
	f.waitIdle(sid)
	f.must("session.send", send("again"))
	f.started("again")
	f.must("session.cancel", &apppb.CancelTurn{SessionId: sid})
	f.waitIdle(sid)

	equal(t, f.items(sid), "user:hello", "agent:hi", "user:again")
	first, second := f.turn(1), f.turn(2)
	if span(first) != "0-2:TURN_STATUS_COMPLETED" || span(second) != "2-3:TURN_STATUS_CANCELLED" || f.session(sid).GetTurns() != 2 {
		t.Fatalf("turns %v, %v", first, second)
	}
	// The agent recorded each prompt; the Node found so.
	if first.GetUnrecorded() || second.GetUnrecorded() || first.GetUsage() == nil {
		t.Fatalf("turns %v, %v", first, second)
	}
	// The first turn started before the transcript had an epoch of its own.
	if !bytes.Equal(first.GetEpoch(), f.epoch()) || !bytes.Equal(second.GetEpoch(), f.epoch()) || first.GetEndedMs() == 0 {
		t.Fatalf("turns %v, %v", first, second)
	}
}

func TestRewrittenTranscriptLosesTheTurnsPlace(t *testing.T) {
	f := newFixture(t)
	create(f)
	f.must("session.send", send("hello"))
	f.started("hello")
	f.agent.release <- nil
	f.waitIdle(sid)
	before := f.epoch()
	f.must("session.send", send("again"))
	f.started("again")
	path := f.agent.TranscriptPath(SessionRef{ID: sid})
	if err := os.WriteFile(path, []byte("user\tx\tnew\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.agent.release <- nil
	f.waitIdle(sid)
	if r := f.turn(2); span(r) != "2-?:TURN_STATUS_COMPLETED" || !bytes.Equal(r.GetEpoch(), before) {
		t.Fatalf("turn %v", r)
	}
}

// A turn the Node was running when it stopped ends without a place.
func TestAbandonedTurnIsInterrupted(t *testing.T) {
	f := newFixture(t)
	f.must("session.create", &apppb.CreateSession{Agent: "gate", Id: sid, Cwd: t.TempDir()})
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		if err := saveTurn(tx, sid, &apppb.Turn{Id: turnID(1), StartedMs: 1}); err != nil {
			return err
		}
		return saveSession(tx, &apppb.Session{Id: sid, State: apppb.SessionState_SESSION_STATE_RUNNING, Turns: 1})
	}); err != nil {
		t.Fatal(err)
	}
	f.app.touch(sid)
	f.waitIdle(sid)
	if r := f.turn(1); span(r) != "0-?:TURN_STATUS_INTERRUPTED" || r.GetEndedMs() == 0 {
		t.Fatalf("turn %v", r)
	}
}
