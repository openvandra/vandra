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
			offer(&apppb.Model{Id: "other"}, &apppb.Model{Id: "big", Efforts: []*apppb.Effort{{Id: "low"}}})
			f.must("session.update", &apppb.UpdateSession{SessionId: sid, Model: proto.String("big"), Effort: proto.String("low")})
			g.release <- nil
			f.send(sid, "first")
			f.started("first")
			f.waitIdle(sid)
			if s := f.session(sid); s.CustomModel || s.Native == "" || s.Effort != "low" {
				t.Errorf("listed choice was not applied: %v", s)
			}
			offer(&apppb.Model{Id: "other"})
			g.release <- nil
			f.send(sid, "second")
			f.waitIdle(sid)
			if s := f.session(sid); s.GetLastTurn().GetCode() != "model_unavailable" || g.replies.Load() != 1 {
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
	seedReadyLocalAccount(t, f, id, "a@example.com", "Extra", nil, []*apppb.Model{{Id: "old"}})
	f.must("session.create", &apppb.CreateSession{Id: sid, Agent: "gate", Provider: id, Cwd: t.TempDir(), Model: "old"})
	g.mu.Lock()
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
