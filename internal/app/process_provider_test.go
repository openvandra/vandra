package app

import (
	"context"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	planA = "accountcccccccccccccccccca"
	planB = "accountbbbbbbbbbbbbbbbbbba"
)

// switchedGate runs on Claude accounts, as Claude Code does: while its
// process for a session carries earlier work it holds a turn with other
// settings, and that process may begin a turn on its own and say what it
// sees of the plan it was started with, which it reports.
type switchedGate struct {
	*wakes
	refuse  atomic.Bool
	woken   atomic.Int32
	on      atomic.Pointer[string]
	settled atomic.Pointer[func(string)]
}

func (g *switchedGate) Held(context.Context, SessionRef) (bool, error) { return g.refuse.Load(), nil }
func (g *switchedGate) Settles(settled func(string))                   { g.settled.Store(&settled) }

func (g *switchedGate) Processes(context.Context) (map[string]Process, error) {
	on := g.on.Load()
	if on == nil {
		return nil, nil
	}
	return map[string]Process{sid: {Pid: os.Getpid(), Provider: *on, ProviderKnown: true}}, nil
}

func (*switchedGate) ProviderDialects() []string { return nil }
func (*switchedGate) ClaudeAccount() bool        { return true }

func (g *switchedGate) Turn(ctx context.Context, s SessionRef, p Prompt, out Output) error {
	if g.refuse.Load() {
		return ErrEarlierWork
	}
	on := providerID(s.Provider)
	g.on.Store(&on)
	return g.gate.Turn(ctx, s, p, out)
}

func (g *switchedGate) FollowWoken(_ context.Context, _ SessionRef, out Output) error {
	g.mu.Lock()
	g.awake = false
	g.mu.Unlock()
	defer g.woken.Add(1)
	return out.Limits([]*apppb.LimitWindow{{Id: "five_hour", Label: "5 hours", Kind: apppb.LimitKind_LIMIT_KIND_FIVE_HOUR,
		UsedFraction: proto.Float64(.95), Status: apppb.LimitStatus_LIMIT_STATUS_WARNING}})
}

// twoPlans saves two Claude accounts on f and creates the session on the
// first.
func twoPlans(t *testing.T, f *fixture) {
	for _, id := range []string{planA, planB} {
		f.must("provider.save", &apppb.SaveProvider{Id: id, Name: id, Kind: apppb.ProviderKind_PROVIDER_KIND_ACCOUNT, Secret: "synthetic-" + id, Local: true})
	}
	f.must("session.create", &apppb.CreateSession{Agent: "gate", Id: sid, Title: "t", Cwd: t.TempDir(), Provider: planA, Model: "big"})
}

func switchedFixture(t *testing.T) (*fixture, *switchedGate) {
	g := &switchedGate{wakes: &wakes{}}
	f := newFixtureWith(t, func(gt *gate) Agent { g.gate = gt; return g }, func(a *App) {
		a.Secrets = filepath.Join(t.TempDir(), "secrets")
	})
	twoPlans(t, f)
	f.must("session.send", send("on a"))
	f.started("on a")
	f.agent.release <- nil
	f.waitIdle(sid)
	f.must("session.update", &apppb.UpdateSession{SessionId: sid, Provider: proto.String(planB), Model: proto.String("big"), Effort: proto.String("")})
	return f, g
}

func (f *fixture) wakeSwitched(g *switchedGate, n int32) {
	g.wake()
	f.eventually("woken turn", func() bool { return g.woken.Load() == n })
	f.waitIdle(sid)
}

// A session switched to another account while its process still runs on
// the first: what that process says of its plan is the first account's,
// never the one the session now names, until a turn starts one on it.
func TestAProcessReportsItsOwnPlanAfterTheSessionSwitches(t *testing.T) {
	f, g := switchedFixture(t)
	g.refuse.Store(true)
	f.must("session.send", send("on b"))
	f.eventually("held", func() bool { return f.queueIndex(sid).GetWaitingForEarlierWork() })
	f.wakeSwitched(g, 1)
	if rows := f.rows(limits); rows[planA] == nil || rows[planB] != nil {
		t.Fatalf("the first account's process reported to %v", keysOf(rows))
	}

	// Once the held message has started a process on the second, it is
	// the second's.
	g.refuse.Store(false)
	(*g.settled.Load())(sid)
	f.started("on b")
	f.agent.release <- nil
	f.waitIdle(sid)
	f.wakeSwitched(g, 2)
	if f.rows(limits)[planB] == nil {
		t.Fatal("the second account's process reported elsewhere")
	}
}

// A process whose account was removed is still followed, and what it says
// of a plan is recorded on none: not the account gone, nor the session's.
func TestAProcessOnARemovedAccountIsFollowedWithoutItsPlan(t *testing.T) {
	f, g := switchedFixture(t)
	f.must("provider.delete", &apppb.DeleteProvider{Id: planA, Expected: f.providerRevision(planA)})
	f.wakeSwitched(g, 1)
	if r := f.turn(2); !r.GetWoken() || r.GetOutcome().GetStatus() != apppb.TurnStatus_TURN_STATUS_COMPLETED {
		t.Fatalf("the process's turn: %v", r)
	}
	if rows := f.rows(limits); len(rows) != 0 {
		t.Fatalf("its plan was recorded on %v", keysOf(rows))
	}
}

// carriedPlan is carryOn on Claude accounts, reporting of its plan as it
// is followed again.
type carriedPlan struct{ *carryOn }

func (*carriedPlan) ProviderDialects() []string { return nil }
func (*carriedPlan) ClaudeAccount() bool        { return true }

func (c *carriedPlan) Reattach(ctx context.Context, s SessionRef, out Output) error {
	if err := out.Limits([]*apppb.LimitWindow{{Id: "five_hour", Label: "5 hours", Kind: apppb.LimitKind_LIMIT_KIND_FIVE_HOUR,
		UsedFraction: proto.Float64(.95), Status: apppb.LimitStatus_LIMIT_STATUS_WARNING}}); err != nil {
		return err
	}
	return c.carryOn.Reattach(ctx, s, out)
}

// A turn the Node left running is followed again on the account it
// started on, though the session moved to another meanwhile.
func TestAReattachedTurnStaysOnTheAccountItStartedOn(t *testing.T) {
	c := &carriedPlan{carryOn: &carryOn{}}
	secrets := filepath.Join(t.TempDir(), "secrets")
	f := newFixtureWith(t, func(g *gate) Agent { c.gate = g; return c }, func(a *App) { a.Secrets = secrets })
	twoPlans(t, f)
	f.must("session.send", send("on a"))
	f.started("on a")
	f.stopWith(ErrDetached)
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		s, err := loadSession(tx, sid)
		if err != nil {
			return err
		}
		s.Provider = planB
		return saveSession(tx, s)
	}); err != nil {
		t.Fatal(err)
	}

	f.app = New(f.offered)
	f.app.Secrets = secrets
	f.srv = openState(f.app, f.store)
	f.start()
	f.started("reattached")
	f.agent.release <- nil
	f.waitIdle(sid)
	if rows := f.rows(limits); rows[planA] == nil || rows[planB] != nil {
		t.Fatalf("the turn started on the first account reported to %v", keysOf(rows))
	}
}

func keysOf[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}
