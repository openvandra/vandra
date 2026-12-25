package app

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// ended has session id's latest turn have ended as o.
func (f *fixture) ended(id string, o *apppb.TurnOutcome) {
	f.t.Helper()
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		s, r, err := lastRecord(tx, id)
		if err != nil {
			return err
		}
		r.Outcome, s.LastTurn = o, o
		return errors.Join(saveTurn(tx, id, r), saveSession(tx, s))
	}); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) stopLeft(id string) bool {
	f.t.Helper()
	_, ok, err := f.srv.Get(f.ctx, wakeStops, id)
	if err != nil {
		f.t.Fatal(err)
	}
	return ok
}

func (f *fixture) readLast(id string) *apppb.ReadTurn {
	f.t.Helper()
	b, err := (sessionReader{f.app}).Query(f.ctx, keywire.Peer{}, mustMarshal(&apppb.ReadSession{Id: id}))
	if err != nil {
		f.t.Fatal(err)
	}
	var page apppb.SessionRead
	if err := proto.Unmarshal(b, &page); err != nil || len(page.Turns) == 0 {
		f.t.Fatalf("read %v, %v", &page, err)
	}
	return page.Turns[len(page.Turns)-1]
}

// How a turn ended stays as it was, whatever that is: the note is no
// failure of it, and brings no retry and no event.
func TestANoteLeavesHowItsTurnEnded(t *testing.T) {
	f, agent, child := residentChild(t)
	for _, o := range []*apppb.TurnOutcome{
		{Status: apppb.TurnStatus_TURN_STATUS_COMPLETED},
		{Status: apppb.TurnStatus_TURN_STATUS_FAILED, Code: "provider_unavailable", Error: "gone", ProviderName: "Relay"},
	} {
		f.ended(child, proto.CloneOf(o))
		_, before := f.feed(nil)
		agent.waits(f, child, keptProcess(), 1000)
		if n := f.trims(true); n != 1 {
			t.Fatalf("asked %d", n)
		}
		s := f.session(child)
		if s.GetState() != apppb.SessionState_SESSION_STATE_IDLE || s.GetRetry() != nil {
			t.Fatalf("left %v, to retry %v", s.GetState(), s.GetRetry())
		}
		for _, got := range []*apppb.TurnOutcome{s.GetLastTurn(), f.record(child, s.GetTurns())} {
			w := got.GetNote().GetWakeupsStopped()
			if w.GetReason() != apppb.WakeupsStopReason_WAKEUPS_STOP_REASON_MEMORY || len(w.GetWakeups()) != 1 || w.GetWakeups()[0].GetDueMs() != farDue {
				t.Fatalf("says %v", got)
			}
			got.Note = nil
			if !proto.Equal(got, o) {
				t.Fatalf("ended as %v, want %v", got, o)
			}
		}
		if later, _ := f.feed(&before.Cursor); len(later) != 0 {
			t.Fatalf("reported %v", later)
		}
		if f.stopLeft(child) {
			t.Fatal("still held to be stopping")
		}
		if got := f.readLast(child); got.GetRole() != "notice" || !strings.Contains(got.GetText(), "recurring") || !strings.Contains(got.GetText(), "short of memory") {
			t.Fatalf("reads as %v", got)
		}
	}
}

// A Node may end with the note written and the process not known to have
// ended: the next one takes the note back only if the process is there.
func TestAStopCutOffIsSettled(t *testing.T) {
	cut := errors.New("cut off")
	for name, c := range map[string]struct {
		// ended says the process ended before the Node did, and next is
		// what the next Node finds.
		ended bool
		next  *Process
		says  bool
	}{
		"before the process ended": {next: &Process{Pid: 7, Wakes: "cron"}},
		"after it ended":           {ended: true, says: true},
		"after another began":      {ended: true, next: &Process{Pid: 8}, says: true},
	} {
		t.Run(name, func(t *testing.T) {
			f, agent, child := residentChild(t)
			earlier := &apppb.TurnNote{AtMs: 5}
			f.ended(child, &apppb.TurnOutcome{Status: apppb.TurnStatus_TURN_STATUS_COMPLETED, Note: earlier})
			agent.waits(f, child, keptProcess(), 1000)
			agent.stopSession = func(id string) error {
				if c.ended {
					agent.processes.Delete(id)
				}
				return cut
			}
			if n := f.trims(true); n != 1 {
				t.Fatalf("asked %d", n)
			}
			f.stop()
			f.restart()
			if !f.stopLeft(child) || f.session(child).GetLastTurn().GetNote().GetWakeupsStopped() == nil {
				t.Fatal("nothing left of the stop")
			}
			// Nothing is held to have ended that cannot be asked after.
			agent.unavailable.Store(true)
			if err := f.app.settleWakeStops(f.ctx); err == nil || !f.stopLeft(child) {
				t.Fatalf("settled blindly: %v", err)
			}
			agent.unavailable.Store(false)
			if c.next != nil {
				agent.processes.Store(child, *c.next)
			}
			if err := f.app.settleWakeStops(f.ctx); err != nil || f.stopLeft(child) {
				t.Fatalf("not settled: %v", err)
			}
			s := f.session(child)
			for _, o := range []*apppb.TurnOutcome{s.GetLastTurn(), f.record(child, s.GetTurns())} {
				if says := o.GetNote().GetWakeupsStopped() != nil; says != c.says || !says && !proto.Equal(o.GetNote(), earlier) {
					t.Fatalf("says %v, want stopped %v", o.GetNote(), c.says)
				}
			}
		})
	}
}

// A process the next Node has not taken on yet is listed by another id than
// its own: it is not held to be another until it is known.
func TestAStopCutOffWaitsForWhatIsNotTakenOn(t *testing.T) {
	for name, c := range map[string]struct {
		taken *Process
		says  bool
	}{
		"the same":        {taken: &Process{Pid: 7}},
		"another":         {taken: &Process{Pid: 8}, says: true},
		"ended after all": {says: true},
	} {
		t.Run(name, func(t *testing.T) {
			f, agent, child := residentChild(t)
			agent.waits(f, child, keptProcess(), 1000)
			agent.stopSession = func(string) error { return errors.New("cut off") }
			f.trims(true)
			agent.processes.Store(child, Process{Pid: 6, Carries: true})
			if err := f.app.settleWakeStops(f.ctx); err != nil || !f.stopLeft(child) {
				t.Fatalf("settled before it was taken on: %v", err)
			}
			if agent.processes.Delete(child); c.taken != nil {
				agent.processes.Store(child, *c.taken)
			}
			if err := f.app.settleWakeStops(f.ctx); err != nil || f.stopLeft(child) {
				t.Fatalf("not settled: %v", err)
			}
			if n := f.session(child).GetLastTurn().GetNote(); (n != nil) != c.says {
				t.Fatalf("says %v, want stopped %v", n, c.says)
			}
		})
	}
}

// A stop that cannot be read keeps none of the others from being settled.
func TestAStopThatCannotBeReadHoldsUpNoOther(t *testing.T) {
	f, agent, child := residentChild(t)
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error { return tx.Put(wakeStops, sidA, []byte("{")) }); err != nil {
		t.Fatal(err)
	}
	agent.waits(f, child, keptProcess(), 1000)
	agent.stopSession = func(string) error { return errors.New("cut off") }
	f.trims(true)
	if !f.stopLeft(child) {
		t.Fatal("nothing to settle")
	}
	if err := f.app.settleWakeStops(f.ctx); err != nil || f.stopLeft(child) {
		t.Fatalf("not settled: %v", err)
	}
}

// slowAgent says what it runs only once it is no longer waited for.
type slowAgent struct{ *residentAgent }

func (slowAgent) Processes(ctx context.Context) (map[string]Process, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

// An agent that does not say what it runs keeps no stop waiting for good.
func TestAStopWaitsOnlySoLongForWhatRuns(t *testing.T) {
	// Each waits for all of processesAsk.
	startsProcesses(t)
	f, agent, child := residentChild(t)
	l := &lease{generation: &generation{Offered: Offered{Agent: slowAgent{agent}}}}
	for name, stop := range map[string]func(context.Context) error{
		"for its wakeups": func(ctx context.Context) error { return f.app.stopWaking(ctx, child, wakesWhy{}, l) },
		"idle":            func(ctx context.Context) error { return f.app.stopIdle(ctx, child, l) },
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(f.ctx, 2*processesAsk)
			defer cancel()
			if err := stop(ctx); !errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil {
				t.Fatalf("gave %v, waited to the end: %v", err, ctx.Err())
			}
			agent.runs(t, child)
		})
	}
}

// The stop is taken back from the turn that has it once others follow,
// and from no other.
func TestAStopCutOffIsSettledAfterAnotherTurn(t *testing.T) {
	f, agent, child := residentChild(t)
	agent.waits(f, child, keptProcess(), 1000)
	agent.stopSession = func(string) error { return errors.New("cut off") }
	f.trims(true)
	turn := f.session(child).GetTurns()
	f.goesOn(child)
	agent.processes.Store(child, keptProcess())
	if err := f.app.settleWakeStops(f.ctx); err != nil {
		t.Fatal(err)
	}
	if o := f.record(child, turn); o == nil || o.GetNote() != nil {
		t.Fatalf("its record says %v", o)
	}
	if o := f.session(child).GetLastTurn(); o.GetStatus() != apppb.TurnStatus_TURN_STATUS_COMPLETED || o.GetNote() != nil {
		t.Fatalf("last turn %v", o)
	}
}

// Where the session cannot say so, or it is not known what came of an
// earlier stop, its process stays.
func TestWakeupsAreNotStoppedUnsaid(t *testing.T) {
	for name, spoil := range map[string]func(tx state.Tx, id string, turns int64) error{
		"no turn to say it under": func(tx state.Tx, id string, turns int64) error { return tx.Delete(turnsOf(id), turnID(turns)) },
		"an unreadable stop":      func(tx state.Tx, id string, _ int64) error { return tx.Put(wakeStops, id, []byte("{")) },
	} {
		t.Run(name, func(t *testing.T) {
			f, agent, child := residentChild(t)
			agent.waits(f, child, keptProcess(), 1000)
			turns := f.session(child).GetTurns()
			if err := f.srv.Update(f.ctx, func(tx state.Tx) error { return spoil(tx, child, turns) }); err != nil {
				t.Fatal(err)
			}
			stopped := false
			agent.stopSession = func(string) error { stopped = true; return nil }
			why := wakesWhy{reason: apppb.WakeupsStopReason_WAKEUPS_STOP_REASON_MEMORY}
			if err := f.app.askStop(child, stopAsk{idleOnly: true, wakes: why}); err != nil {
				t.Fatal(err)
			}
			f.stopsDone()
			agent.runs(t, child)
			if n := f.session(child).GetLastTurn().GetNote(); stopped || n != nil {
				t.Fatalf("stopped %v, and says %v", stopped, n)
			}
		})
	}
}

// goesOn has session id run one more turn.
func (f *fixture) goesOn(id string) {
	f.t.Helper()
	turn := f.session(id).GetTurns()
	f.send(id, "go on")
	f.eventually("the next turn ends", func() bool {
		s := f.session(id)
		return s.GetTurns() > turn && s.GetState() == apppb.SessionState_SESSION_STATE_IDLE
	})
}

func TestNoteTextTellsEachWakeup(t *testing.T) {
	now := time.Now()
	p := Process{MoreWakeups: 2}
	for range maxNoted + 1 {
		p.Wakeups = append(p.Wakeups, &apppb.ScheduledWakeup{Kind: apppb.WakeupKind_WAKEUP_KIND_SELF, Schedule: "not cron"})
	}
	n := stoppedNote(p, wakesWhy{apppb.WakeupsStopReason_WAKEUPS_STOP_REASON_TOO_MANY, 40}, now)
	w := n.GetWakeupsStopped()
	if len(w.GetWakeups()) != maxNoted || w.GetMore() != 3 || w.GetMost() != 40 || w.GetWakeups()[0].GetDueMs() != 0 {
		t.Fatalf("notes %v", w)
	}
	if got := noteText(n); !strings.Contains(got, "at most 40") || !strings.Contains(got, "time unknown") || !strings.Contains(got, "3 more") {
		t.Fatalf("reads %q", got)
	}
	if got := noteText(&apppb.TurnNote{AtMs: 1}); got != "" {
		t.Fatalf("a kind not known reads %q", got)
	}
}
