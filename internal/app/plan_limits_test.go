package app

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	keywire "github.com/Bowl42/keywire/go"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

type planGate struct {
	*gate
	windows []*apppb.LimitWindow
	err     error
	calls   atomic.Int32
	// afterTurns counts the asks made as a turn ended.
	afterTurns atomic.Int32
}

func (g *planGate) PlanLimits(_ context.Context, afterTurn bool) ([]*apppb.LimitWindow, error) {
	if afterTurn {
		g.afterTurns.Add(1)
	}
	g.calls.Add(1)
	return g.windows, g.err
}

func groupWindow(id, group string) *apppb.LimitWindow {
	w := testWindow(id)
	w.Kind, w.Group = apppb.LimitKind_LIMIT_KIND_WEEK, group
	return w
}

func TestLimitsReadKeepsEachAgentsPlanAlone(t *testing.T) {
	var acp, terminal, failing, bad *planGate
	f := newFixtureWith(t, func(g *gate) Agent {
		acp = &planGate{gate: g, windows: []*apppb.LimitWindow{groupWindow("gemini-weekly", "Gemini Models"), groupWindow("3p-weekly", "Claude and GPT models")}}
		return acp
	}, func(a *App) {
		a.gens.register(Offered{ID: "agy-acp", Name: "Antigravity", Agent: acp}, "")
		terminal = &planGate{gate: acp.gate, windows: []*apppb.LimitWindow{groupWindow("w", "G")}}
		a.gens.register(Offered{ID: "agy", Name: "Antigravity CLI", Agent: terminal}, "")
		failing = &planGate{gate: acp.gate, err: errors.New("no plan")}
		a.gens.register(Offered{ID: "failing", Name: "Failing", Agent: failing}, "")
		bad = &planGate{gate: acp.gate, windows: []*apppb.LimitWindow{groupWindow("w", "bad\x00group")}}
		a.gens.register(Offered{ID: "bad", Name: "Bad", Agent: bad}, "")
	})
	f.eventually("the Node to run", func() bool {
		f.app.mu.Lock()
		defer f.app.mu.Unlock()
		return f.app.runCtx != nil
	})
	ask, _ := proto.Marshal(&apppb.ReadLimits{})
	query := limitsReader{f.app}
	if _, err := query.Query(f.ctx, keywire.Peer{Role: keywire.RoleMember}, ask); err != nil {
		t.Fatal(err)
	}
	f.eventually("reads to end", func() bool {
		return f.rows(limits)["home:agy-acp"] != nil && failing.calls.Load() == 1 && bad.calls.Load() == 1
	})
	rows := f.rows(limits)
	row := &apppb.ProviderLimits{}
	if err := proto.Unmarshal(rows["home:agy-acp"], row); err != nil || len(row.GetWindows()) != 2 ||
		row.GetWindows()[1].GetGroup() != "Claude and GPT models" || row.GetWindows()[0].GetAgent() != "agy-acp" {
		t.Fatalf("agy-acp's plan: %v, %v", row, err)
	}
	// The Antigravity mode not in use is not asked; a failing or malformed
	// read keeps nothing and stops no other.
	if terminal.calls.Load() != 0 || rows["home:agy"] != nil {
		t.Fatal("the terminal mode's agy was read while ACP is in use")
	}
	if rows["home:failing"] != nil || rows["home:bad"] != nil {
		t.Fatalf("failing or malformed reads kept: %v", rows)
	}
	// A plan read moments ago is not read again for a person asking, even
	// where its plugin has forgotten it was; one that failed is asked again.
	before := acp.calls.Load()
	if _, err := query.Query(f.ctx, keywire.Peer{Role: keywire.RoleMember}, ask); err != nil {
		t.Fatal(err)
	}
	f.eventually("the failed read to be asked again", func() bool { return failing.calls.Load() == 2 && bad.calls.Load() == 2 })
	time.Sleep(50 * time.Millisecond)
	if acp.calls.Load() != before {
		t.Fatalf("a fresh plan read again: %d times", acp.calls.Load()-before)
	}
}

func TestLimitsReadAnswersAtOnceAndOutlivesItsCaller(t *testing.T) {
	var plan *slowPlanGate
	f := newFixtureWith(t, func(g *gate) Agent {
		plan = &slowPlanGate{planGate: planGate{gate: g, windows: []*apppb.LimitWindow{groupWindow("gemini-weekly", "Gemini Models")}}, let: make(chan struct{})}
		return plan
	})
	f.eventually("the Node to run", func() bool {
		f.app.mu.Lock()
		defer f.app.mu.Unlock()
		return f.app.runCtx != nil
	})
	ask, _ := proto.Marshal(&apppb.ReadLimits{})
	caller, leave := context.WithCancel(f.ctx)
	// The read waits; the query must not.
	if _, err := (limitsReader{f.app}).Query(caller, keywire.Peer{Role: keywire.RoleMember}, ask); err != nil {
		t.Fatal(err)
	}
	leave()
	f.eventually("the read to start", func() bool { return plan.waiting.Load() })
	close(plan.let)
	f.eventually("the read to be kept after its caller left", func() bool { return f.rows(limits)["home:gate"] != nil })
}

// slowPlanGate reads its plan only once let, to show a turn never waits
// for it.
type slowPlanGate struct {
	planGate
	let     chan struct{}
	waiting atomic.Bool
	// asked counts the reads begun, let through or not.
	asked atomic.Int32
}

func (g *slowPlanGate) PlanLimits(ctx context.Context, afterTurn bool) ([]*apppb.LimitWindow, error) {
	g.asked.Add(1)
	g.waiting.Store(true)
	select {
	case <-g.let:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return g.planGate.PlanLimits(ctx, afterTurn)
}

func TestATurnEndingReadsThePlanBehindIt(t *testing.T) {
	var plan *slowPlanGate
	f := newFixtureWith(t, func(g *gate) Agent {
		plan = &slowPlanGate{planGate: planGate{gate: g, windows: []*apppb.LimitWindow{groupWindow("gemini-weekly", "Gemini Models")}}, let: make(chan struct{})}
		return plan
	})
	create(f)
	f.must("session.send", send("hello"))
	f.started("hello")
	f.agent.release <- nil
	// The turn has ended while the read it asked for still waits.
	f.waitIdle(sid)
	if f.lastTurn(sid) != apppb.TurnStatus_TURN_STATUS_COMPLETED.String() {
		t.Fatalf("turn ended %s", f.lastTurn(sid))
	}
	close(plan.let)
	f.eventually("the plan read after the turn to be kept", func() bool { return f.rows(limits)["home:gate"] != nil })
	if plan.afterTurns.Load() != 1 {
		t.Fatalf("asked %d times as a turn ended", plan.afterTurns.Load())
	}
}

// TestAReadAfterATurnWaitsAloneAndEndsWithItsSession: a read after a turn
// that waits keeps neither the session's next turn from running nor its
// end, is the only one to wait, and archiving the session ends it.
func TestAReadAfterATurnWaitsAloneAndEndsWithItsSession(t *testing.T) {
	var plan *slowPlanGate
	f := newFixtureWith(t, func(g *gate) Agent {
		plan = &slowPlanGate{planGate: planGate{gate: g, windows: []*apppb.LimitWindow{groupWindow("gemini-weekly", "Gemini Models")}}, let: make(chan struct{})}
		return plan
	})
	create(f)
	for _, prompt := range []string{"hello", "again"} {
		f.must("session.send", send(prompt))
		f.started(prompt)
		f.agent.release <- nil
		f.waitIdle(sid)
		if f.lastTurn(sid) != apppb.TurnStatus_TURN_STATUS_COMPLETED.String() {
			t.Fatalf("turn %q ended %s", prompt, f.lastTurn(sid))
		}
		f.eventually("the read after the first turn to wait", plan.waiting.Load)
	}
	if plan.asked.Load() != 1 {
		t.Fatalf("%d reads began, want the one waiting", plan.asked.Load())
	}
	f.must("session.archive", &apppb.ArchiveSession{SessionId: sid})
	f.eventually("the read to end", func() bool {
		if !f.app.plans.start("gate") {
			return false
		}
		f.app.plans.done("gate")
		return true
	})
	if f.rows(limits)["home:gate"] != nil {
		t.Fatal("kept the read of an archived session")
	}
}
