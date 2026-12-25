package app

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/apppb"
)

type listing struct {
	*gate
	tasks atomic.Bool
	live  atomic.Pointer[map[string]time.Time]
	// answer, if set, says whether Processes answers.
	answer func() bool
}

func (l *listing) Processes(context.Context) (map[string]Process, error) {
	if l.answer != nil && !l.answer() {
		return nil, errors.New("not now")
	}
	return map[string]Process{sid: {Tasks: l.tasks.Load()}}, nil
}

func (l *listing) Live(context.Context) (map[string]time.Time, error) {
	if live := l.live.Load(); live != nil {
		return *live, nil
	}
	return nil, errors.New("not known")
}

// An update waits for a task only the agent's process tells of, as one the
// Node cannot read off the transcript, and counts its session once.
func TestTasksAProcessListsHoldAnUpdate(t *testing.T) {
	l := &listing{}
	f := newFixtureWith(t, func(g *gate) Agent { l.gate = g; return l })
	create(f)
	if n, err := f.app.taskedOf(f.ctx, "gate"); err != nil || n != 0 {
		t.Fatalf("%d with none: %v", n, err)
	}
	l.tasks.Store(true)
	shown := map[string]struct{}{}
	if n, err := f.app.taskedOf(f.ctx, "gate"); err != nil || n != 1 {
		t.Fatalf("%d listed: %v", n, err)
	}
	shown[sid] = struct{}{}
	f.app.tasked.Store(&shown)
	if n, err := f.app.taskedOf(f.ctx, "gate"); err != nil || n != 1 {
		t.Fatalf("%d listed and shown: %v", n, err)
	}
	if n, err := f.app.taskedOf(f.ctx, "other"); err != nil || n != 0 {
		t.Fatalf("%d of another agent: %v", n, err)
	}
}

// An agent that does not say what runs in the background is not taken to
// run nothing: its update waits, and fails rather than wait for ever.
func TestAnUpdateDoesNotGoOnUnasked(t *testing.T) {
	defer func(d time.Duration) { maxUnasked = d }(maxUnasked)
	for name, tc := range map[string]struct {
		silent time.Duration
		bound  time.Duration
		phase  apppb.AgentPhase
		code   string
	}{
		"until it says": {3 * drainEvery / 2, time.Minute, apppb.AgentPhase_AGENT_PHASE_SUCCEEDED, ""},
		"never told":    {time.Hour, drainEvery, apppb.AgentPhase_AGENT_PHASE_FAILED, "background_check_failed"},
	} {
		t.Run(name, func(t *testing.T) {
			maxUnasked = tc.bound
			speaks := time.Now().Add(tc.silent)
			answer := func() bool { return time.Now().After(speaks) }
			in := &installer{script: "true", planned: make(chan *apppb.AgentOperation, 8)}
			f, machine := newManagedWith(t, func(m *manager, machine *fakeMachine) {
				m.plan = in.plan
				machine.wrap = func(g *gate) Agent { return &listing{gate: g, answer: answer} }
			})
			devices := newFakeDevices()
			devices.stand("0100000000000000000000000000000000000000000000000000000000000000", "member")
			f.app.Devices = devices
			program := func(fingerprint, version string) {
				machine.install("alpha", alphaInst, fingerprint)
				machine.mu.Lock()
				defer machine.mu.Unlock()
				inst := machine.programs["alpha"][0].Installation
				inst.Method, inst.Writable, inst.Version, inst.Target = apppb.InstallMethod_INSTALL_METHOD_NPM, true, version, "/opt/lib/node_modules/alpha/cli.js"
			}
			program("1", "1.0.0")
			f.app.mgr.reconcile(f.ctx)
			in.before = func() {
				if !answer() {
					t.Error("the update went on before the agent said what runs")
				}
				program("2", "2.0.0")
			}
			if err := f.manage("agent.update", member, &apppb.UpdateAgent{OperationId: op1, Agent: "alpha", ExpectedRevision: 1, Installation: alphaInst}); err != nil {
				t.Fatal(err)
			}
			if op := f.waitPhase(op1, tc.phase); op.GetError().GetCode() != tc.code {
				t.Fatalf("ended with %v", op.GetError())
			}
		})
	}
}

// An agent that answers but not in the short time its turns are held is
// asked for as long, and no less for having failed to before a long wait.
func TestAnUpdateCountsOnlyTimeUnaskedWhileTurnsAreHeld(t *testing.T) {
	defer func(d time.Duration) { maxUnasked = d }(maxUnasked)
	maxUnasked = 3 * drainEvery / 2
	for name, tc := range map[string]struct {
		silent int
		want   error
	}{
		"long wait between": {2, nil},
		"never":             {1 << 30, errUnasked},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			a := New()
			openState(a, memStore())
			gen, _ := a.gens.register(Offered{ID: "alpha"}, "")
			gen.owned = true
			var failed int
			var busy time.Time
			m := &manager{a: a, logs: newOperationLogs(func(string) {}), tasks: func(ctx context.Context, _ string) (int, error) {
				if _, held := ctx.Deadline(); held {
					if failed++; failed > tc.silent {
						return 0, nil
					}
					if failed == 1 && tc.want == nil {
						busy = time.Now().Add(2 * maxUnasked)
					}
					return 0, errors.New("too slow")
				}
				if time.Now().Before(busy) {
					return 1, nil
				}
				return 0, nil
			}}
			go func() {
				for {
					select {
					case reply := <-a.backgroundCheck:
						reply <- nil
					case <-ctx.Done():
						return
					}
				}
			}()
			time.AfterFunc(20*time.Second, cancel)
			_, err := m.drain(ctx, &apppb.AgentOperation{Id: op1, Agent: "alpha"}, []string{"alpha"}, func(g *generation) bool { return g == gen })
			if !errors.Is(err, tc.want) {
				t.Fatalf("ended with %v, want %v", err, tc.want)
			}
		})
	}
}

// A task an earlier process of the session began, and never told the end
// of, does not hold the process that runs it now; one it may have begun
// does, as does any while its start is not known.
func TestTasksOfAnEarlierProcessHoldNoLaterOne(t *testing.T) {
	l := &listing{}
	f := newFixtureWith(t, func(g *gate) Agent { l.gate = g; return l })
	create(f)
	f.must("session.send", send("hello"))
	<-l.started
	l.release <- nil
	f.waitIdle(sid)
	x, err := f.app.transcripts.index(f.ctx, sid)
	if err != nil || x == nil {
		t.Fatalf("no index: %v", err)
	}
	began := time.UnixMilli(100_000)
	held := func(want bool, since int64) {
		t.Helper()
		x.background.Store(&[]*apppb.BackgroundTask{{Task: "m", Call: "c", SinceMs: since}})
		if tasked, known := f.app.taskState(sid); !tasked || !known {
			t.Fatalf("not held before it is judged: %t, %t", tasked, known)
		}
		if err := f.app.refreshBackground(f.ctx); err != nil {
			t.Fatal(err)
		}
		if tasked, known := f.app.taskState(sid); tasked != want || !known {
			t.Fatalf("since %d: tasked %t, known %t", since, tasked, known)
		}
	}
	held(true, 50_000)
	l.live.Store(&map[string]time.Time{f.session(sid).GetNative(): began})
	held(false, 50_000)
	held(true, 100_500)
}
