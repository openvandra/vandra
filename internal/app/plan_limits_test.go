package app

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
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
	f.eventually("the read to end", func() bool { return planIdle(f.app, "gate") })
	if f.rows(limits)["home:gate"] != nil {
		t.Fatal("kept the read of an archived session")
	}
}

// planIdle says whether no read of agent's plan runs.
func planIdle(a *App, agent string) bool {
	a.plans.mu.Lock()
	defer a.plans.mu.Unlock()
	return a.plans.plans["home:"+agent] == nil
}

// scriptedPlan answers each plan read with what the test sends it.
type scriptedPlan struct {
	*gate
	answers chan scriptedAnswer
	calls   atomic.Int32
}

type scriptedAnswer struct {
	windows []*apppb.LimitWindow
	err     error
	deliver <-chan struct{}
}

func (s *scriptedPlan) PlanLimits(ctx context.Context, _ bool) ([]*apppb.LimitWindow, error) {
	s.calls.Add(1)
	select {
	case a := <-s.answers:
		if a.deliver != nil {
			<-a.deliver
		}
		return a.windows, a.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// planApp is a Node whose agent "gate", signed in, reads its plan as
// the test answers.
func planApp(t *testing.T) (*App, *scriptedPlan, func() map[string]float64) {
	t.Helper()
	reader := &scriptedPlan{gate: &gate{}, answers: make(chan scriptedAnswer)}
	a := New(Offered{ID: "gate", Agent: reader})
	srv := openState(a, memStore())
	t.Cleanup(func() { _ = srv.Close() })
	limitsMust(t, a.publishAgents(t.Context()))
	limitsMust(t, srv.Update(t.Context(), func(tx state.Tx) error {
		for _, id := range []string{"a", "b", "c"} {
			if err := saveSession(tx, &apppb.Session{Id: id, Agent: "gate"}); err != nil {
				return err
			}
		}
		return saveAccount(tx, "gate", &apppb.AgentAccount{Label: "First"}, nil)
	}))
	kept := func() map[string]float64 {
		got := map[string]float64{}
		b, ok, err := srv.Get(t.Context(), limits, "home:gate")
		limitsMust(t, err)
		if !ok {
			return got
		}
		var row apppb.ProviderLimits
		limitsMust(t, proto.Unmarshal(b.Data, &row))
		for _, w := range row.Windows {
			got[w.Id] = w.GetUsedFraction()
		}
		return got
	}
	return a, reader, kept
}

// turnEnded does for session what the end of a turn of the sign-in does.
func turnEnded(t *testing.T, a *App, session string) {
	version, _, err := a.srv.Get(t.Context(), sharePrivate, homePlanVersion+"gate")
	limitsMust(t, err)
	a.readPlanAfterTurn(t.Context(), session, "gate", string(version.Data))
}

func TestSharedPlanReplyAfterArchive(t *testing.T) {
	for _, archive := range []string{"owner", "both", "both-reversed"} {
		t.Run(archive, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				node, reader, kept := planApp(t)
				turnEnded(t, node, "a")
				reader.answers <- scriptedAnswer{err: &PlanLater{After: 30 * time.Second}}
				synctest.Wait()
				turnEnded(t, node, "b")
				time.Sleep(30 * time.Second)
				deliver := make(chan struct{})
				reader.answers <- scriptedAnswer{windows: []*apppb.LimitWindow{testWindow("five")}, deliver: deliver}
				synctest.Wait()
				if archive == "both-reversed" {
					node.plans.archived("b")
				}
				node.plans.archived("a")
				if archive == "both" {
					node.plans.archived("b")
				}
				close(deliver)
				synctest.Wait()
				if archive == "owner" {
					reader.answers <- scriptedAnswer{}
					synctest.Wait()
				}
				got := kept()
				if (got["five"] == .4) != (archive == "owner") || !planIdle(node, "gate") {
					t.Fatalf("shared reply after archive: %v, calls %d", got, reader.calls.Load())
				}
			})
		})
	}
}

func TestPlanReadAfterGenerationChange(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		node, old, kept := planApp(t)
		held, err := node.gens.acquire(t.Context(), "gate")
		limitsMust(t, err)
		defer held.release()
		turnEnded(t, node, "a")
		old.answers <- scriptedAnswer{err: &PlanLater{After: time.Hour}}
		synctest.Wait()
		if count := node.gens.leasedWhere(func(gen *generation) bool { return gen == held.generation }); count != 1 {
			t.Fatalf("leases during cooldown: %d", count)
		}
		next := &scriptedPlan{gate: &gate{}, answers: make(chan scriptedAnswer, 2)}
		node.offerAgent(t.Context(), Offered{ID: "gate", Agent: next}, "", false)
		synctest.Wait()
		next.answers <- scriptedAnswer{}
		synctest.Wait()
		turnEnded(t, node, "b")
		next.answers <- scriptedAnswer{windows: []*apppb.LimitWindow{testWindow("five")}}
		synctest.Wait()
		if got := kept(); got["five"] != .4 || old.calls.Load() != 1 || !planIdle(node, "gate") {
			t.Fatalf("after reload: old calls %d, new calls %d, kept %v", old.calls.Load(), next.calls.Load(), got)
		}
	})
}

func TestPlanReadAfterAccountChange(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		node, reader, kept := planApp(t)
		turnEnded(t, node, "a")
		reader.answers <- scriptedAnswer{err: &PlanLater{After: time.Hour}}
		synctest.Wait()
		limitsMust(t, node.srv.Update(t.Context(), func(tx state.Tx) error {
			return saveAccount(tx, "gate", &apppb.AgentAccount{Label: "Second"}, nil)
		}))
		turnEnded(t, node, "b")
		synctest.Wait()
		node.readPlanAfterTurn(t.Context(), "a", "gate", "")
		node.plans.archived("a")
		if reader.calls.Load() != 2 {
			t.Fatal("new account waited for the previous cooldown")
		}
		reader.answers <- scriptedAnswer{windows: []*apppb.LimitWindow{testWindow("five")}}
		synctest.Wait()
		if got := kept(); got["five"] != .4 || !planIdle(node, "gate") {
			t.Fatalf("after account change: %v", got)
		}
	})
}

// TestReadsAfterTurnsGoOnFromOneToTheNext: a turn that ends while a read
// after another runs is read after in its turn, however that one ends:
// with its session archived as it waits, or answered.
func TestReadsAfterTurnsGoOnFromOneToTheNext(t *testing.T) {
	for _, first := range []string{"archived", "answered"} {
		t.Run(first, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				a, reader, kept := planApp(t)
				turnEnded(t, a, "a")
				synctest.Wait()
				if first == "archived" {
					reader.answers <- scriptedAnswer{err: &PlanLater{After: 30 * time.Second}}
				}
				turnEnded(t, a, "b")
				turnEnded(t, a, "c")
				turnEnded(t, a, "b")
				a.plans.archived("c")
				synctest.Wait()
				if first == "archived" {
					a.plans.archived("a")
					time.Sleep(30 * time.Second)
					reader.answers <- scriptedAnswer{}
				} else {
					reader.answers <- scriptedAnswer{}
				}
				synctest.Wait()
				reader.answers <- scriptedAnswer{windows: []*apppb.LimitWindow{testWindow("five")}}
				synctest.Wait()
				if got := kept(); got["five"] != .4 || !planIdle(a, "gate") {
					t.Fatalf("after the turn of b: %v, idle %v", got, planIdle(a, "gate"))
				}
			})
		})
	}
}

// TestReadAfterATurnWaitsBeforeTakingWhatIsKept: what was kept while a read
// waited to be asked is older than what it reads; what was kept after it
// was asked is not.
func TestReadAfterATurnWaitsBeforeTakingWhatIsKept(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a, reader, kept := planApp(t)
		event := func(fraction float64) {
			w := testWindow("five")
			w.UsedFraction = proto.Float64(fraction)
			limitsMust(t, a.bridgeLimits("gate", nil)(t.Context(), []*apppb.LimitWindow{w}))
		}
		read := func(fraction float64) scriptedAnswer {
			w := testWindow("five")
			w.UsedFraction = proto.Float64(fraction)
			return scriptedAnswer{windows: []*apppb.LimitWindow{w}}
		}
		turnEnded(t, a, "a")
		reader.answers <- scriptedAnswer{err: &PlanLater{After: 30 * time.Second}}
		synctest.Wait()
		event(.4)
		time.Sleep(30 * time.Second)
		synctest.Wait()
		if reader.calls.Load() != 2 {
			t.Fatalf("%d reads asked, want the one waited for", reader.calls.Load())
		}
		reader.answers <- read(.9)
		synctest.Wait()
		if got := kept(); got["five"] != .9 {
			t.Fatalf("read after the wait: %v", got)
		}
		turnEnded(t, a, "a")
		synctest.Wait()
		event(.95)
		reader.answers <- read(.9)
		synctest.Wait()
		if got := kept(); got["five"] != .95 {
			t.Fatalf("read answered after a later event: %v", got)
		}
	})
}

// TestAnArchivedSessionsTurnIsNotReadAfter: archiving a session as its
// turn ends, before the read after it begins, leaves it unread.
func TestAnArchivedSessionsTurnIsNotReadAfter(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a, reader, _ := planApp(t)
		limitsMust(t, a.srv.Update(t.Context(), func(tx state.Tx) error {
			session, err := loadSession(tx, "a")
			if err != nil {
				return err
			}
			return a.unlistOnly(tx, session)
		}))
		turnEnded(t, a, "a")
		synctest.Wait()
		if reader.calls.Load() != 0 || !planIdle(a, "gate") {
			t.Fatalf("read %d times after an archived session's turn", reader.calls.Load())
		}
	})
}
