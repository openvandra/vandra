package app

import (
	"context"
	"reflect"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/uri"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func TestReselectListedModelRevokesCustomFlag(t *testing.T) {
	for _, provider := range []string{"", uri.NewID().String()} {
		t.Run("account="+provider, func(t *testing.T) {
			f, g := newLocalAccountFixture(t, func(_ *App, g *localAccountGate) {
				if provider != "" {
					g.probeFn = readyLocalAccountProbe("a@example.com", "Extra")
				}
			})
			waitModels(t, f)
			g.bind = true
			if provider != "" {
				saveLocalAccount(t, f, provider, "Extra", "gate")
			}
			offer := func(list ...*apppb.Model) {
				if provider != "" {
					seedReadyLocalAccount(t, f, provider, "a@example.com", "Extra", nil, list)
					return
				}
				setDefaultModels(t, f, g, list)
			}
			offer(&apppb.Model{Name: "Default"})
			f.must("session.create", &apppb.CreateSession{Id: sid, Agent: "gate", Provider: provider, Cwd: t.TempDir(), Model: "big"})
			f.must("session.update", &apppb.UpdateSession{SessionId: sid, Effort: proto.String("")})
			if !f.session(sid).CustomModel {
				t.Fatal("cold effort change lost the typed choice")
			}
			offer(&apppb.Model{Id: "other"})
			g.mu.Lock()
			g.turnHook = func(_ context.Context, s SessionRef, p Prompt, out Output) (bool, error) {
				if s.CustomModel != (p.Text == "typed") || s.ResetEffort != (p.Text == "pending" || p.Text == "reset") {
					t.Errorf("%s: custom=%v reset=%v", p.Text, s.CustomModel, s.ResetEffort)
				}
				if p.Text == "reset" {
					ConfirmEffortReset(out)
				}
				return false, nil
			}
			g.mu.Unlock()
			run := func(text string) {
				t.Helper()
				g.release <- nil
				f.send(sid, text)
				f.started(text)
				f.waitIdle(sid)
			}
			run("typed")
			offer(&apppb.Model{Id: "other"}, &apppb.Model{Id: "big", Efforts: []*apppb.Effort{{Id: "low"}}})
			f.must("session.update", &apppb.UpdateSession{SessionId: sid, Model: proto.String("big"), Effort: proto.String("low")})
			run("first")
			if s := f.session(sid); s.CustomModel || s.Native == "" || s.Effort != "low" {
				t.Errorf("listed choice was not applied: %v", s)
			}
			f.must("session.update", &apppb.UpdateSession{SessionId: sid, Effort: proto.String("")})
			run("pending")
			if !f.session(sid).GetResetEffort() {
				t.Fatal("successful prompt lost an unconfirmed reset")
			}
			run("reset")
			if f.session(sid).GetResetEffort() {
				t.Error("the next turn will repeat an already completed reset")
			}
			offer(&apppb.Model{Id: "other"})
			g.release <- nil
			f.send(sid, "second")
			f.waitIdle(sid)
			if s := f.session(sid); s.GetLastTurn().GetCode() != "model_unavailable" || g.replies.Load() != 4 {
				t.Fatalf("removed model reached the agent: %v", s.GetLastTurn())
			}
		})
	}
}

func TestClearEffortOnDefaultModel(t *testing.T) {
	for _, provider := range []string{"", uri.NewID().String()} {
		t.Run("account="+provider, func(t *testing.T) {
			list := []*apppb.Model{{Name: "Default", Efforts: []*apppb.Effort{{Id: "low"}}}}
			f, _ := newLocalAccountFixture(t, func(_ *App, g *localAccountGate) {
				g.defaultModels = list
			})
			f.eventually("default model", func() bool {
				models := f.agentRow("gate").GetModels()
				return len(models) == 1 && len(models[0].GetEfforts()) == 1
			})
			if provider != "" {
				saveLocalAccount(t, f, provider, "Extra", "gate")
				seedReadyLocalAccount(t, f, provider, "a@example.com", "Extra", nil, list)
			}
			f.must("session.create", &apppb.CreateSession{Id: sid, Agent: "gate", Provider: provider, Cwd: t.TempDir(), Effort: "low"})
			f.must("session.update", &apppb.UpdateSession{SessionId: sid, Effort: proto.String("")})
			if s := f.session(sid); !s.ResetEffort || s.Model != "" || s.CustomModel || s.Effort != "" {
				t.Fatalf("default model lost reset: %v", s)
			}
		})
	}
}

type independentCompactGate struct {
	*localAccountGate
	compactions atomic.Int32
}

func (*independentCompactGate) CompactsWithoutChatModel() {}

func (g *independentCompactGate) Compact(_ context.Context, _ SessionRef, out Output) error {
	g.compactions.Add(1)
	out.Submitted()
	return nil
}

func TestQueuedCompactionAfterChatModelRemoval(t *testing.T) {
	for _, tc := range []struct {
		name, provider string
		usesChatModel  bool
	}{
		{name: "default login"},
		{name: "added account", provider: uri.NewID().String()},
		{name: "requires chat model", usesChatModel: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := &independentCompactGate{}
			f := newFixtureWith(t, func(base *gate) Agent {
				base.bind = true
				g.localAccountGate = newLocalAccountGate(base)
				if tc.provider != "" {
					g.probeFn = readyLocalAccountProbe("a@example.com", "Extra")
				}
				if tc.usesChatModel {
					return g.localAccountGate
				}
				return g
			}, func(a *App) { a.Secrets = t.TempDir() })
			waitModels(t, f)
			if tc.provider != "" {
				saveLocalAccount(t, f, tc.provider, "Extra", "gate")
			}
			offer := func(model string) {
				list := []*apppb.Model{{Id: model}}
				if tc.provider != "" {
					seedReadyLocalAccount(t, f, tc.provider, "a@example.com", "Extra", nil, list)
					return
				}
				setDefaultModels(t, f, g.localAccountGate, list)
			}
			offer("old")
			f.must("session.create", &apppb.CreateSession{Id: sid, Agent: "gate", Provider: tc.provider, Cwd: t.TempDir(), Model: "old"})
			if f.session(sid).GetCustomModel() {
				t.Fatal("listed model was recorded as custom")
			}
			f.send(sid, "first")
			f.started("first")
			offer("other")
			f.send(sid, "/compact")
			f.send(sid, "next")
			if got := queueKinds(f.queue(sid)); got != "<compact>,next" {
				t.Fatalf("queue %q", got)
			}
			close(g.release)
			f.waitIdle(sid)
			compact := f.turn(2)
			if !compact.GetCompaction() || g.replies.Load() != 1 {
				t.Fatalf("compaction=%v chat submissions=%d", compact, g.replies.Load())
			}
			if tc.usesChatModel {
				if compact.GetOutcome().GetCode() != "model_unavailable" {
					t.Fatalf("model-dependent compaction: %v", compact)
				}
				return
			}
			if g.compactions.Load() != 1 || compact.GetOutcome().GetStatus() != apppb.TurnStatus_TURN_STATUS_COMPLETED {
				t.Fatalf("compactions=%d outcome=%v", g.compactions.Load(), compact.GetOutcome())
			}
			if next := f.turn(3); next.GetPrompt() != "next" || next.GetOutcome().GetCode() != "model_unavailable" {
				t.Fatalf("chat after compaction: %v", next)
			}
		})
	}
}

func catalogAccount(t *testing.T) (*fixture, *localAccountGate, accountProbeKey) {
	t.Helper()
	g := newLocalAccountGate(&gate{})
	a := New(Offered{ID: "gate", Agent: g})
	a.runCtx = t.Context()
	f := &fixture{t: t, app: a, ctx: t.Context(), srv: openState(a, memStore())}
	t.Cleanup(func() { _ = f.srv.Close() })
	key := accountProbeKey{uri.NewID().String(), newKeyVersion()}
	row := &apppb.Provider{Id: key.id, Agent: "gate", Kind: apppb.ProviderKind_PROVIDER_KIND_AGENT_ACCOUNT,
		Local: true, KeyVersion: key.version, State: apppb.AgentState_AGENT_STATE_READY, AccountModels: []*apppb.Model{{Name: "Default"}}}
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		if err := putMessage(tx, providers, key.id, row); err != nil {
			return err
		}
		return putMessage(tx, sessions, sid, &apppb.Session{Id: sid, Agent: "gate", Provider: key.id, Model: "b"})
	}); err != nil {
		t.Fatal(err)
	}
	return f, g, key
}

func TestLocalAccountRefreshWaitsForStartupWrite(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, g, key := catalogAccount(t)
		a := f.app
		release := make(chan struct{})
		g.probeFn = func(_ context.Context, _ string, discover bool) (*apppb.PluginAccountProbeResult, error) {
			model := "fresh"
			if !discover {
				model = "stale"
				<-release
			}
			g.mu.Lock()
			g.modelReadHook = func(context.Context) ([]*apppb.Model, error) { return []*apppb.Model{{Id: model}}, nil }
			g.mu.Unlock()
			return &apppb.PluginAccountProbeResult{Account: g.defaultAccount, Models: []*apppb.Model{{Id: model}}}, nil
		}
		go a.probeLocalAccounts(f.ctx, "", false)
		synctest.Wait()
		a.queueLocalAccountProbe("gate")
		a.queueLocalAccountProbe("")
		synctest.Wait()
		if len(g.probed) != 1 {
			t.Errorf("refresh overtook startup: %v", g.probed)
		}
		close(release)
		synctest.Wait()
		row := loadProviderRow(t, f, key.id)
		if models := row.GetAccountModels(); len(g.probed) != 2 || len(models) != 1 || models[0].GetId() != "fresh" {
			t.Fatalf("probes %v, models %v", g.probed, models)
		}
		a.queueLocalAccountProbe("gate")
		synctest.Wait()
		if len(g.probed) != 3 {
			t.Fatalf("later refresh not run: %v", g.probed)
		}
	})
}

type restartingModelGate struct {
	*coldModelsGate
	block   atomic.Bool
	release chan struct{}
}

func (g *restartingModelGate) Declares(c reflect.Type) bool {
	if c == reflect.TypeFor[SessionModelSource]() && g.block.Load() {
		<-g.release
	}
	return true
}

func TestModelRefreshDoesNotWaitForPluginInitialization(t *testing.T) {
	for _, filter := range []string{"alpha", ""} {
		t.Run("filter="+filter, func(t *testing.T) {
			g := &restartingModelGate{release: make(chan struct{})}
			f, machine := newManagedWith(t, func(_ *manager, m *fakeMachine) {
				m.wrap = func(base *gate) Agent {
					g.coldModelsGate = &coldModelsGate{modeledGate: modeledGate{base}}
					return g
				}
			})
			machine.install("alpha", alphaInst, "1")
			f.app.mgr.reconcile(f.ctx)
			g.block.Store(true)
			done := make(chan error, 1)
			go func() { done <- f.manage("agent.refresh", member, &apppb.RefreshAgents{Agent: filter}) }()
			select {
			case err := <-done:
				close(g.release)
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(time.Second):
				close(g.release)
				if err := <-done; err != nil {
					t.Log(err)
				}
				t.Fatal("refresh waited for capability lookup during plugin initialization")
			}
		})
	}
}

func TestExplicitModelRefreshWaitsForLease(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g := &coldModelsGate{modeledGate: modeledGate{&gate{}}}
		a := New(Offered{ID: "gate", Name: "Gate", Agent: g})
		srv := openState(a, memStore())
		defer func() { _ = srv.Close() }()
		ctx, cancel := context.WithCancel(context.Background())
		defer func() { cancel(); a.turns.Wait() }()
		a.runCtx = ctx
		_, lift, err := a.gens.gate("gate")
		if err != nil {
			t.Fatal(err)
		}
		defer lift()
		if err := srv.Update(ctx, func(tx state.Tx) error {
			a.refreshSessionModels(tx, "gate")
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if g.warm.Load() {
			t.Fatal("discovery started without a lease")
		}
		lift()
		synctest.Wait()
		if !g.warm.Load() {
			t.Fatal("discovery dropped during a temporary gate")
		}
	})
}

type rejectingModelGate struct {
	*coldModelsGate
}

func (g *rejectingModelGate) Turn(context.Context, SessionRef, Prompt, Output) error {
	g.warm.Store(true)
	return ErrModelUnavailable
}

func TestRejectedModelReadsLearnedCatalog(t *testing.T) {
	for _, initial := range [][]*apppb.Model{{{Name: "Default"}}, {{Id: "old"}}} {
		f := newFixtureWith(t, func(g *gate) Agent {
			return &rejectingModelGate{&coldModelsGate{modeledGate: modeledGate{g}, initial: initial}}
		})
		f.eventually("initial list", func() bool {
			f.app.mu.Lock()
			defer f.app.mu.Unlock()
			return len(f.app.models["gate"]) == 1
		})
		f.must("session.create", &apppb.CreateSession{Id: sid, Agent: "gate", Cwd: t.TempDir(), Model: "old"})
		f.send(sid, "one")
		f.waitIdle(sid)
		if s := f.session(sid); s.GetLastTurn().GetCode() != "model_unavailable" {
			t.Fatal(s.LastTurn)
		}
		waitModels(t, f)
	}
}

func TestCancelledTurnReadsLearnedCatalog(t *testing.T) {
	for _, provider := range []string{"", uri.NewID().String()} {
		t.Run("account="+provider, func(t *testing.T) {
			cold := []*apppb.Model{{Name: "Default"}}
			f, g := newLocalAccountFixture(t, func(_ *App, g *localAccountGate) {
				g.defaultModels = cold
			})
			f.eventually("cold catalog", func() bool {
				return len(f.agentRow("gate").GetModels()) == 1
			})
			if provider != "" {
				saveLocalAccount(t, f, provider, "Extra", "gate")
				seedReadyLocalAccount(t, f, provider, "a@example.com", "Extra", nil, cold)
			}
			f.must("session.create", &apppb.CreateSession{Id: sid, Agent: "gate", Provider: provider, Cwd: t.TempDir()})
			f.send(sid, "first")
			f.started("first")
			g.mu.Lock()
			g.defaultModels = []*apppb.Model{{Id: "learned"}}
			g.mu.Unlock()
			f.must("turn.cancel", &apppb.CancelTurn{SessionId: sid})
			f.waitIdle(sid)
			if status := f.session(sid).GetLastTurn().GetStatus(); status != apppb.TurnStatus_TURN_STATUS_CANCELLED {
				t.Fatalf("turn status = %v", status)
			}
			f.eventually("catalog learned before cancellation", func() bool {
				if provider != "" {
					list := loadProviderRow(t, f, provider).GetAccountModels()
					return len(list) == 1 && list[0].GetId() == provider
				}
				list := f.agentRow("gate").GetModels()
				return len(list) == 1 && list[0].GetId() == "learned"
			})
		})
	}
}

func TestAccountCatalogFollowsPluginAfterProbe(t *testing.T) {
	for _, scenario := range []string{"late startup", "fresh discovery"} {
		t.Run(scenario, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f, g, key := catalogAccount(t)
				a, gen := f.app, f.app.gens.currentOf("gate")
				read, probe := make(chan struct{}), make(chan struct{})
				latest := []*apppb.Model{{Id: "a"}, {Id: "b"}}
				current := latest
				fresh := scenario == "fresh discovery"
				g.modelReadHook = func(context.Context) ([]*apppb.Model, error) {
					<-read
					return current, nil
				}
				g.probeFn = func(_ context.Context, _ string, discover bool) (*apppb.PluginAccountProbeResult, error) {
					<-probe
					if discover {
						return &apppb.PluginAccountProbeResult{Models: current}, nil
					}
					return &apppb.PluginAccountProbeResult{Account: g.defaultAccount, Models: []*apppb.Model{{Name: "Default"}}}, nil
				}
				if fresh {
					current = latest[:1]
				}
				a.refreshAccountCatalog(gen, key)
				synctest.Wait()
				go a.probeLocalAccounts(f.ctx, "gate", fresh)
				synctest.Wait()
				close(read)
				synctest.Wait()
				if got := loadProviderRow(t, f, key.id).AccountModels; len(got) != len(current) || got[0].Id != "a" {
					t.Fatalf("first read did not commit: %v", got)
				}
				current = latest
				close(probe)
				synctest.Wait()
				row := loadProviderRow(t, f, key.id)
				if !fresh && row.GetAccount().GetEmail() != g.defaultAccount.Email {
					t.Error("late startup lost the account update")
				}
				if got := row.GetAccountModels(); len(g.modelReads) != 2 || len(got) != 2 || got[0].Id != "a" || got[1].Id != "b" {
					t.Errorf("after probe: reads=%d row=%v", len(g.modelReads), row)
				}
				s := f.session(sid)
				tr := &turn{agent: g, ref: SessionRef{Model: s.Model, CustomModel: s.CustomModel, Provider: &Provider{ID: s.Provider}}}
				if err := a.checkTurnChoice(f.ctx, sid, tr); err != nil {
					t.Fatalf("saved model rejected: %v", err)
				}
			})
		})
	}
}

func TestMatchingProbeFollowsOlderAccountRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, g, key := catalogAccount(t)
		a := f.app
		latest := a.withFamilies([]*apppb.Model{{Id: "a"}, {Id: "b"}})
		seedReadyLocalAccount(t, f, key.id, "a@example.com", "Extra", nil, latest)
		release := make(chan struct{})
		g.modelReadHook = func(context.Context) ([]*apppb.Model, error) {
			<-release
			return []*apppb.Model{{Id: "a"}}, nil
		}
		a.refreshAccountCatalog(a.gens.currentOf("gate"), key)
		synctest.Wait()
		g.modelReadHook = func(context.Context) ([]*apppb.Model, error) { return latest, nil }
		g.probeFn = func(context.Context, string, bool) (*apppb.PluginAccountProbeResult, error) {
			return &apppb.PluginAccountProbeResult{Models: latest}, nil
		}
		a.probeLocalAccounts(f.ctx, "gate", true)
		synctest.Wait()
		if len(g.modelReads) != 1 {
			t.Errorf("reads overlapped: %v", g.modelReads)
		}
		close(release)
		synctest.Wait()
		got := loadProviderRow(t, f, key.id).GetAccountModels()
		if len(g.modelReads) != 2 || !modelsEqual(got, latest) {
			t.Fatalf("matching discovery lost to stale read: reads=%d models=%v", len(g.modelReads), got)
		}
	})
}

func TestAccountCatalogCoalescesLateRejections(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, g, key := catalogAccount(t)
		a := f.app
		gen := a.gens.currentOf("gate")
		dispatch := func(model string) *turn {
			t.Helper()
			seedReadyLocalAccount(t, f, key.id, "a@example.com", "Extra", nil, []*apppb.Model{{Id: model}})
			tr := &turn{agent: g, lease: &lease{generation: gen}, homeVersion: key.version,
				ref: SessionRef{Model: model, Provider: &Provider{ID: key.id, Kind: apppb.ProviderKind_PROVIDER_KIND_AGENT_ACCOUNT}}}
			if err := a.checkTurnChoice(f.ctx, sid, tr); err != nil {
				t.Fatal(err)
			}
			return tr
		}
		// The rejection of A is delayed until the read for C is underway.
		older, newer := dispatch("a"), dispatch("c")
		release := make(chan struct{})
		g.modelReadHook = func(ctx context.Context) ([]*apppb.Model, error) {
			<-release
			if ctx.Err() != nil {
				t.Error("late rejection cancelled an active read")
			}
			return []*apppb.Model{{Id: "b"}}, nil
		}
		a.refreshSessionCatalog(newer, ErrModelUnavailable)
		synctest.Wait()
		for range 2 {
			a.refreshSessionCatalog(older, ErrModelUnavailable)
		}
		synctest.Wait()
		if len(g.modelReads) != 1 {
			t.Errorf("overlapping reads: %v", g.modelReads)
		}
		close(release)
		synctest.Wait()
		if list := loadProviderRow(t, f, key.id).AccountModels; len(g.modelReads) != 2 || len(list) != 1 || list[0].Id != "b" {
			t.Fatalf("reads=%d models=%v", len(g.modelReads), list)
		}
	})
}

func TestAccountCatalogRechecksLoginBeforeRereading(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, g, key := catalogAccount(t)
		gen, lift, err := f.app.gens.gate("gate")
		if err != nil {
			t.Fatal(err)
		}
		release := make(chan struct{})
		g.modelReadHook = func(context.Context) ([]*apppb.Model, error) {
			<-release
			return []*apppb.Model{{Id: "stale"}}, nil
		}
		f.app.refreshAccountCatalog(gen, key)
		synctest.Wait()
		if len(g.modelReads) != 0 {
			t.Error("read without a lease")
		}
		lift()
		synctest.Wait()
		f.app.refreshAccountCatalog(gen, key)
		row := loadProviderRow(t, f, key.id)
		row.KeyVersion, row.AccountModels = newKeyVersion(), nil
		if err := f.srv.Update(f.ctx, func(tx state.Tx) error { return putMessage(tx, providers, key.id, row) }); err != nil {
			t.Fatal(err)
		}
		close(release)
		synctest.Wait()
		if list := loadProviderRow(t, f, key.id).AccountModels; len(g.modelReads) != 1 || len(list) != 0 {
			t.Fatalf("reads=%d models=%v", len(g.modelReads), list)
		}
	})
}

func TestAccountCatalogRetriesColdReads(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, g, key := catalogAccount(t)
		gen := f.app.gens.currentOf("gate")
		release := make(chan struct{})
		g.modelReadHook = func(context.Context) ([]*apppb.Model, error) {
			<-release
			return nil, context.DeadlineExceeded
		}
		f.app.refreshAccountCatalog(gen, key)
		synctest.Wait()
		g.modelReadHook = func(context.Context) ([]*apppb.Model, error) { return []*apppb.Model{{Name: "Default"}}, nil }
		f.app.refreshAccountCatalog(gen, key)
		close(release)
		synctest.Wait()
		g.modelReadHook = nil
		f.app.refreshAccountCatalog(gen, key)
		synctest.Wait()
		if list := loadProviderRow(t, f, key.id).AccountModels; len(g.modelReads) != 3 || len(list) != 1 || list[0].Id != key.id {
			t.Fatalf("reads=%d models=%v", len(g.modelReads), list)
		}
	})
}
