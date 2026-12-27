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
			f, g := newLocalAccountFixture(t)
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
				f.app.mu.Lock()
				f.app.models["gate"] = list
				f.app.mu.Unlock()
			}
			offer(&apppb.Model{Name: "Default"})
			f.must("session.create", &apppb.CreateSession{Id: sid, Agent: "gate", Provider: provider, Cwd: t.TempDir(), Model: "big"})
			f.must("session.update", &apppb.UpdateSession{SessionId: sid, Effort: proto.String("")})
			if !f.session(sid).CustomModel {
				t.Fatal("cold effort change lost the typed choice")
			}
			offer(&apppb.Model{Id: "other"})
			g.mu.Lock()
			g.turnHook = func(_ context.Context, s SessionRef, p Prompt, _ Output) (bool, error) {
				if s.CustomModel != (p.Text == "typed") || s.ResetEffort != (p.Text == "reset") {
					t.Errorf("%s: custom=%v reset=%v", p.Text, s.CustomModel, s.ResetEffort)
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
			run("reset")
			if f.session(sid).GetResetEffort() {
				t.Error("the next turn will repeat an already completed reset")
			}
			offer(&apppb.Model{Id: "other"})
			g.release <- nil
			f.send(sid, "second")
			f.waitIdle(sid)
			if s := f.session(sid); s.GetLastTurn().GetCode() != "model_unavailable" || g.replies.Load() != 3 {
				t.Fatalf("removed model reached the agent: %v", s.GetLastTurn())
			}
		})
	}
}

func TestLocalAccountRefreshWaitsForStartupWrite(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		g := newLocalAccountGate(&gate{})
		a := New(Offered{ID: "gate", Agent: g})
		srv := openState(a, memStore())
		defer func() { _ = srv.Close() }()
		a.runCtx = ctx
		id := uri.NewID().String()
		row := &apppb.Provider{Id: id, Agent: "gate", Kind: apppb.ProviderKind_PROVIDER_KIND_AGENT_ACCOUNT, Local: true, KeyVersion: newKeyVersion()}
		if err := srv.Update(ctx, func(tx state.Tx) error {
			return putMessage(tx, providers, id, row)
		}); err != nil {
			t.Fatal(err)
		}

		release := make(chan struct{})
		g.probeFn = func(_ context.Context, _ string, discover bool) (*apppb.PluginAccountProbeResult, error) {
			model := "fresh"
			if !discover {
				model = "stale"
				<-release
			}
			return &apppb.PluginAccountProbeResult{Account: g.defaultAccount, Models: []*apppb.Model{{Id: model}}}, nil
		}
		go a.probeLocalAccounts(ctx, "", false)
		synctest.Wait()
		a.queueLocalAccountProbe("gate")
		a.queueLocalAccountProbe("")
		synctest.Wait()
		if len(g.probed) != 1 {
			t.Errorf("refresh overtook startup: %v", g.probed)
		}
		close(release)
		synctest.Wait()
		if err := srv.Update(ctx, func(tx state.Tx) error {
			var err error
			row, err = loadProvider(tx, id)
			return err
		}); err != nil {
			t.Fatal(err)
		}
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

func TestRejectedLocalAccountModelReadsLearnedCatalog(t *testing.T) {
	f, g := newLocalAccountFixture(t)
	id := uri.NewID().String()
	saveLocalAccount(t, f, id, "Extra", "gate")
	seedReadyLocalAccount(t, f, id, "a@example.com", "Extra", nil, nil)
	g.mu.Lock()
	g.modelReadHook = func() ([]*apppb.Model, error) { return []*apppb.Model{{Id: "old"}}, nil }
	g.mu.Unlock()
	f.must("session.create", &apppb.CreateSession{Id: sid, Agent: "gate", Provider: id, Cwd: t.TempDir()})
	g.release <- nil
	f.send(sid, "warm up")
	f.waitIdle(sid)
	f.eventually("first account read", func() bool {
		list := loadProviderRow(t, f, id).GetAccountModels()
		return len(list) == 1 && list[0].GetId() == "old"
	})
	f.must("session.update", &apppb.UpdateSession{SessionId: sid, Model: proto.String("old")})
	g.mu.Lock()
	g.modelReadHook = nil
	g.turnHook = func(context.Context, SessionRef, Prompt, Output) (bool, error) {
		return true, ErrModelUnavailable
	}
	g.mu.Unlock()
	f.send(sid, "one")
	f.waitIdle(sid)
	if s := f.session(sid); s.GetLastTurn().GetCode() != "model_unavailable" {
		t.Fatal(s.LastTurn)
	}
	f.eventually("account models after rejection", func() bool {
		list := loadProviderRow(t, f, id).GetAccountModels()
		return len(list) == 1 && list[0].GetId() == id
	})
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

func TestTurnCatalogReadRetriesAndSurvivesOlderProbe(t *testing.T) {
	for _, scenario := range []string{"read error", "default only", "late probe", "rejection during read"} {
		t.Run(scenario, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx := t.Context()
				g := newLocalAccountGate(&gate{})
				a := New(Offered{ID: "gate", Agent: g})
				srv := openState(a, memStore())
				defer func() { _ = srv.Close() }()
				a.runCtx = ctx
				id := uri.NewID().String()
				row := &apppb.Provider{Id: id, Agent: "gate", Kind: apppb.ProviderKind_PROVIDER_KIND_AGENT_ACCOUNT,
					Local: true, State: apppb.AgentState_AGENT_STATE_READY, KeyVersion: newKeyVersion()}
				if err := srv.Update(ctx, func(tx state.Tx) error {
					return putMessage(tx, providers, id, row)
				}); err != nil {
					t.Fatal(err)
				}
				read := func(rejected bool) {
					a.refreshAccountCatalog(a.gens.currentOf("gate"), id, row.KeyVersion, nil, rejected)
					synctest.Wait()
				}
				release := make(chan struct{})
				if scenario == "late probe" {
					g.probeFn = func(context.Context, string, bool) (*apppb.PluginAccountProbeResult, error) {
						<-release
						return &apppb.PluginAccountProbeResult{Account: g.defaultAccount, Models: []*apppb.Model{{Name: "Default"}}}, nil
					}
					go a.probeLocalAccounts(ctx, "gate", false)
					synctest.Wait()
				} else {
					g.modelReadHook = func() ([]*apppb.Model, error) {
						switch scenario {
						case "read error":
							return nil, context.DeadlineExceeded
						case "rejection during read":
							<-release
							return []*apppb.Model{{Id: "stale"}}, nil
						}
						return []*apppb.Model{{Name: "Default"}}, nil
					}
					read(false)
					g.modelReadHook = nil
				}
				read(scenario == "rejection during read")
				close(release)
				synctest.Wait()
				if err := srv.Update(ctx, func(tx state.Tx) error {
					var err error
					row, err = loadProvider(tx, id)
					return err
				}); err != nil {
					t.Fatal(err)
				}
				if list := row.GetAccountModels(); len(list) != 1 || list[0].GetId() != id {
					t.Fatalf("catalog = %v after %d reads", list, len(g.modelReads))
				}
				if scenario == "late probe" && row.GetAccount().GetEmail() != g.defaultAccount.GetEmail() {
					t.Error("the stale catalog also prevented an account status update")
				}
			})
		})
	}
}
