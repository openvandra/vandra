package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/testwait"
	"github.com/Bowl42/vandra/internal/apppb"
)

func (f *fixture) refusal(name string, m *apppb.ArchiveLeaf) string {
	f.t.Helper()
	var r *state.Rejection
	if err := f.do(name, m); !errors.As(err, &r) || r.Code != codeNotIdle {
		f.t.Fatalf("%s: got %v, want %s", name, err, codeNotIdle)
	}
	return r.Message
}

// keepsChild archives sidA with its descendants and has child stay listed
// for a reason with want.
func (f *fixture) keepsChild(child, want string) {
	f.t.Helper()
	out, err := f.app.archive(f.ctx, &archiveRequest{id: sidA, cascade: true})
	if err != nil || len(out.Kept) != 1 || out.Kept[0].Id != child || !strings.Contains(out.Kept[0].Reason, want) {
		f.t.Fatalf("kept %v, %v, want %q", out, err, want)
	}
	if !f.session(sidA).Unlisted || f.session(child).Unlisted {
		f.t.Fatal("archived the wrong sessions")
	}
}

func (agent *residentAgent) runs(t *testing.T, id string) {
	t.Helper()
	if _, live := agent.processes.Load(id); !live {
		t.Fatal("stopped the process")
	}
}

func TestArchiveKeepsScheduledWakeups(t *testing.T) {
	f, agent, child := residentChild(t)
	const when = "next at 2030-01-02 03:04 +00:00"
	agent.processes.Store(child, Process{Wakes: when})
	if got := f.refusal("session.archiveLeaf", &apppb.ArchiveLeaf{SessionId: child}); !strings.Contains(got, "scheduled wakeups") || !strings.Contains(got, when) {
		t.Fatalf("refused with %q", got)
	}
	agent.runs(t, child)
	f.keepsChild(child, when)
	agent.runs(t, child)

	// The way out the refusal names.
	f.must("process.stop", &apppb.StopSession{SessionId: child})
	f.eventually("the process stops", func() bool {
		_, live := agent.processes.Load(child)
		return !live && !f.app.stopBusy(child)
	})
	f.must("session.archiveLeaf", &apppb.ArchiveLeaf{SessionId: child})
}

type refusesStop struct{ err error }

func (r refusesStop) StopForArchive(context.Context, SessionRef) error { return r.err }

func TestArchiveSaysWakeupsAreUnknown(t *testing.T) {
	f, agent, child := residentChild(t)
	agent.stopper = refusesStop{ErrWakesUnknown}
	if got := f.refusal("session.archiveLeaf", &apppb.ArchiveLeaf{SessionId: child}); got != archiveWakesUnknown {
		t.Fatalf("refused with %q", got)
	}
	agent.runs(t, child)
}

// A turn is stopped to archive its session only where the session could
// then be archived.
func TestScheduledWakeupsRefuseBeforeCancelling(t *testing.T) {
	defer func(d time.Duration) { wakesLimit = d }(wakesLimit)
	for name, tc := range map[string]struct {
		wakes string
		check func(context.Context) error
		limit time.Duration
		want  string
	}{
		"scheduled": {wakes: "cron 17 3 * * *", limit: time.Minute, want: archiveWakes("cron 17 3 * * *")},
		"unknown":   {check: func(context.Context) error { return ErrWakesUnknown }, limit: time.Minute, want: archiveWakesTurn},
		"too slow to tell": {check: func(ctx context.Context) error {
			<-ctx.Done()
			return ctx.Err()
		}, limit: 100 * time.Millisecond, want: archiveWakesTurn},
	} {
		t.Run(name, func(t *testing.T) {
			f, agent, child := residentChild(t)
			wakesLimit = tc.limit
			agent.checkWakes = tc.check
			before := agent.n.Load()
			f.send(child, "hold")
			f.eventually("running turn", func() bool { return agent.n.Load() > before })
			agent.processes.Store(child, Process{Wakes: tc.wakes})
			if got := f.refusal("session.archiveLeaf", &apppb.ArchiveLeaf{SessionId: child, CancelOnly: true}); got != tc.want {
				t.Fatalf("refused with %q", got)
			}
			if got := f.session(child).State; got != apppb.SessionState_SESSION_STATE_RUNNING {
				t.Fatalf("turn is %v", got)
			}
			close(agent.hold)
			f.waitIdle(child)
			if got := f.lastTurn(child); got != "TURN_STATUS_COMPLETED" {
				t.Fatalf("turn ended %s", got)
			}
		})
	}
}

func watchTimer(session string) *apppb.WatchSession {
	return &apppb.WatchSession{SessionId: session, Name: "Timer", Source: &apppb.WatchSession_Timer{
		Timer: &apppb.WatchTimer{AtMs: time.Now().Add(time.Hour).UnixMilli()},
	}}
}

func TestArchiveKeepsDescendantsWithTimers(t *testing.T) {
	f, agent, child := residentChild(t)
	f.must("session.watch", watchTimer(child))
	id := f.session(child).Watches[0].Id
	f.keepsChild(child, archiveWatches)
	agent.runs(t, child)
	if got := f.session(child).Watches; len(got) != 1 || got[0].Id != id {
		t.Fatalf("watches %v", got)
	}
}

func TestArchiveKeepsDescendantsWaitingOnACommand(t *testing.T) {
	wait, _ := testwait.Shell(t, "release")
	f, agent, child := residentChild(t, watchHolds(t))
	f.must("session.watch", &apppb.WatchSession{SessionId: child, Name: "Wait", Source: &apppb.WatchSession_Command{
		Command: &apppb.WatchCommand{Mode: "wait", Shell: wait + "exit 7"},
	}})
	waitForWatch(t, f.ctx, func() bool { return f.session(child).Watches[0].Running })
	f.keepsChild(child, archiveWatches)
	agent.runs(t, child)
	// The command still runs, and still wakes the session as it ends.
	if err := os.WriteFile(filepath.Join(f.session(child).Cwd, "release"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	waitForWatch(t, f.ctx, func() bool { return findWatchWake(f, child, `exit="7"`) })
	f.waitIdle(child)
}

func TestArchiveKeepsDescendantsGivenAWatchMeanwhile(t *testing.T) {
	f, agent, child := residentChild(t)
	agent.onStop = func(id string) {
		if id == sidA {
			f.must("session.watch", watchTimer(child))
		}
	}
	f.keepsChild(child, archiveWatches)
	if len(f.session(child).Watches) != 1 {
		t.Fatal("lost the watch")
	}
}

// stopsNode ends Run as it is asked whether it has ended itself, which is
// between an archive's check and the work it then begins.
type stopsNode struct {
	context.Context
	stop func()
}

func (c stopsNode) Err() error {
	c.stop()
	return nil
}

func TestArchiveBeginsNothingOnceTheNodeStops(t *testing.T) {
	f, agent, child := residentChild(t)
	plan := map[string]*archiveCandidate{}
	var session *apppb.Session
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		var err error
		if session, err = loadSession(tx, child); err != nil {
			return err
		}
		plan[child], err = f.app.reserveArchive(tx, session)
		return err
	}); err != nil || plan[child].held == nil {
		t.Fatalf("not reserved: %v", err)
	}
	f.app.prepareArchiveGroup(stopsNode{f.ctx, f.stop}, []*apppb.Session{session}, plan)
	if plan[child].reason != archiveTimeout || plan[child].held == nil {
		t.Fatalf("candidate %+v", plan[child])
	}
	agent.runs(t, child)
	f.app.releaseArchive(plan)
	if f.app.stopBusy(child) {
		t.Fatal("still reserved")
	}
}

type stopDeadline chan time.Duration

func (c stopDeadline) StopForArchive(ctx context.Context, _ SessionRef) error {
	at, _ := ctx.Deadline()
	c <- time.Until(at)
	return nil
}

// An archive for another Node outlasts what stopping processes may take,
// so that a session stuck stopping does not fail the rest.
func TestArchiveForAnotherNodeOutlastsStopping(t *testing.T) {
	defer func(d time.Duration) { archiveLimit = d }(archiveLimit)
	limit := archiveLimit
	archiveLimit = time.Hour
	pair := newNodePair(t)
	oneNodes, twoNodes := pair.nodes()
	one, _ := newMessagingFixture(t, func(a *App) { a.Nodes = oneNodes })
	two, agent, child := residentChild(t, func(a *App) { a.Nodes = twoNodes })
	defer t.Cleanup(func() { one.stop(); two.stop() })
	pair.wire(oneNodes, twoNodes, one.srv, two.srv)
	left := make(stopDeadline, 1)
	agent.stopper = left
	cl, err := oneNodes.Client(one.ctx, twoNodes.self)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cl.Query(one.ctx, archiveActQuery, mustMarshal(&apppb.SessionAct{
		Caller: one.app.sessionURI(sidB), Approved: true, Tool: "session_archive", Args: []byte(`{"Session":"` + two.app.sessionURI(child) + `"}`),
	})); err != nil {
		t.Fatal(err)
	}
	if got := <-left; got <= limit {
		t.Fatalf("%v left of the request, no more than the %v stopping may take", got, limit)
	}
}
