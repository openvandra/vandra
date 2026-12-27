package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// The agent learns its catalog when it opens a session. The Node reads
// Models independently, including once at startup before any session opens.
type coldModelsGate struct {
	modeledGate
	initial []*apppb.Model
	warm    atomic.Bool
}

func (g *coldModelsGate) Models(ctx context.Context) ([]*apppb.Model, error) {
	if g.warm.Load() {
		return g.modeledGate.Models(ctx)
	}
	return proto.CloneOf(&apppb.PluginModels{Models: g.initial}).Models, nil
}

func (g *coldModelsGate) Turn(ctx context.Context, s SessionRef, p Prompt, out Output) error {
	g.warm.Store(true)
	return g.gate.Turn(ctx, s, p, out)
}

func TestResumeBeforeNamedModelsArrive(t *testing.T) {
	for _, tc := range []struct {
		name, effort string
		initial      []*apppb.Model
	}{
		{"default effort", "", []*apppb.Model{{Name: "Default"}}},
		{"explicit effort", "high", []*apppb.Model{{Name: "Default"}}},
		{"empty catalog", "low", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newModeledFixture(t)
			f.agent.bind = true
			f.must("session.create", &apppb.CreateSession{Agent: "gate", Id: sid, Cwd: t.TempDir(), Model: "big", Effort: tc.effort})
			f.must("session.send", send("one"))
			f.started("one")
			f.agent.release <- nil
			f.waitIdle(sid)
			f.stop()

			f.offered.Agent = &coldModelsGate{modeledGate: modeledGate{f.agent}, initial: tc.initial}
			f.restart()
			f.eventually("cold model response", func() bool {
				f.app.mu.Lock()
				defer f.app.mu.Unlock()
				list, ok := f.app.models["gate"]
				return ok && len(list) == len(tc.initial)
			})
			if len(tc.initial) != 0 {
				err := f.do("session.update", &apppb.UpdateSession{SessionId: sid, Effort: proto.String("high")})
				if err == nil || !strings.Contains(err.Error(), "refresh the model list") {
					t.Fatalf("unverified effort while cold: %v", err)
				}
			}
			f.agent.release <- nil
			f.must("session.send", send("two"))
			f.waitIdle(sid)
			s := f.session(sid)
			if s.GetLastTurn().GetStatus() != apppb.TurnStatus_TURN_STATUS_COMPLETED || s.CustomModel {
				t.Fatalf("saved model rejected or changed: %v", s.LastTurn)
			}
			equal(t, f.agent.natives, "", "n1")
			equal(t, f.agent.models, "big/"+tc.effort, "big/"+tc.effort)
			waitModels(t, f)
			f.must("session.update", &apppb.UpdateSession{SessionId: sid, Effort: proto.String("high")})
		})
	}
}

func TestNamedCatalogStillRejectsRemovedModel(t *testing.T) {
	f := newModeledFixture(t)
	f.must("session.create", &apppb.CreateSession{Agent: "gate", Id: sid, Cwd: t.TempDir(), Model: "big"})
	f.stop()
	f.offered.Agent = &coldModelsGate{modeledGate: modeledGate{f.agent}, initial: []*apppb.Model{{Id: "other"}}}
	f.restart()
	f.eventually("new model catalog", func() bool { return len(f.agentRow("gate").GetModels()) == 1 })
	f.must("session.send", send("keep my choice"))
	f.waitIdle(sid)
	if s := f.session(sid); s.GetLastTurn().GetCode() != "model_unavailable" || s.Model != "big" || f.agent.replies.Load() != 0 {
		t.Fatalf("removed model ran or was replaced: %v", s)
	}
}

func TestModelFailureNoticeAndLog(t *testing.T) {
	var logs exitLogCapture
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	defer slog.SetDefault(previous)

	f := newProvidedFixture(t)
	f.must("provider.save", endpoint("old-model"))
	f.must("session.create", &apppb.CreateSession{Agent: "gate", Id: sid, Cwd: t.TempDir(), Provider: pid, Model: "old-model"})
	f.must("provider.save", endpoint("new-model"))
	f.must("session.send", send("private-prompt"))
	f.waitIdle(sid)
	page := readOne(f, "")
	if len(page.Turns) != 1 || page.Turns[0].Role != "notice" || !strings.Contains(page.Turns[0].Text, "model") {
		t.Errorf("missing model failure notice: %v", page)
	}

	other, _ := recoveryFixture(t, errors.New("private-agent-error"), 1)
	other.must("session.send", send("private-prompt"))
	other.waitIdle(sid)
	otherPage := readOne(other, "")
	logs.Lock()
	defer logs.Unlock()
	if !strings.Contains(logs.String(), "code=model_unavailable") {
		t.Error("missing model failure code in logs")
	}
	for _, sensitive := range []string{"private-prompt", "private-agent-error", secret} {
		if strings.Contains(logs.String(), sensitive) || strings.Contains(page.String(), sensitive) || strings.Contains(otherPage.String(), sensitive) {
			t.Fatal("failure exposed private content")
		}
	}
}

func (*coldModelsGate) AccountModels(context.Context, string) ([]*apppb.Model, error) {
	return nil, nil
}

func (g *coldModelsGate) DiscoverModels(context.Context) error {
	g.warm.Store(true)
	return nil
}

func TestRefreshDiscoversSessionModels(t *testing.T) {
	f, machine := newManagedWith(t, func(_ *manager, m *fakeMachine) {
		m.wrap = func(g *gate) Agent {
			return &coldModelsGate{modeledGate: modeledGate{g}, initial: []*apppb.Model{{Id: "old"}}}
		}
	})
	machine.install("alpha", alphaInst, "1")
	f.app.mgr.reconcile(f.ctx)
	f.eventually("passive catalog", func() bool {
		list := f.agentRow("alpha").GetModels()
		return len(list) == 1 && list[0].GetId() == "old"
	})
	if err := f.manage("agent.refresh", member, &apppb.RefreshAgents{Agent: "alpha"}); err != nil {
		t.Fatal(err)
	}
	f.eventually("explicit discovery", func() bool {
		list := f.agentRow("alpha").GetModels()
		return len(list) == 2 && list[1].GetId() == "big"
	})
}

func TestColdModelReadRetriesUntilNamedChoicesArrive(t *testing.T) {
	for _, agent := range []Agent{modeledGate{&gate{}}, &discoveringCatalog{gate: &gate{}}, &coldModelsGate{}} {
		a := New(Offered{ID: "gate", Agent: agent})
		gen := a.gens.currentOf("gate")
		tr := &turn{lease: &lease{generation: gen}, coldModels: true}
		check := func(err error, want bool) {
			t.Helper()
			before := gen.modelPoke.wait()
			a.refreshSessionCatalog(tr, err)
			if woke := before != gen.modelPoke.wait(); woke != want {
				t.Errorf("%T cold=%v result=%v: wake=%v", agent, tr.coldModels, err, woke)
			}
		}
		_, learns := agent.(*coldModelsGate)
		check(errors.New("failed after opening"), learns)
		check(context.Canceled, learns)
		check(nil, learns)
		check(nil, learns)
		tr.coldModels = false
		check(nil, false)
		check(errors.New("failed after opening"), false)
		check(ErrModelUnavailable, learns)
	}
}

func TestOrdinaryEmptyCatalogStillRejects(t *testing.T) {
	f := newModeledFixture(t)
	f.must("session.create", &apppb.CreateSession{Agent: "gate", Id: sid, Cwd: t.TempDir(), Model: "big"})
	for _, list := range [][]*apppb.Model{nil, {{Name: "Default"}}} {
		f.app.mu.Lock()
		f.app.models["gate"] = list
		f.app.mu.Unlock()
		tr := &turn{agent: f.app.agent("gate"), ref: SessionRef{ID: sid, Model: "big"}}
		if err := f.app.checkTurnChoice(f.ctx, sid, tr); !errors.Is(err, ErrModelUnavailable) {
			t.Errorf("accepted unlisted model with %v: %v", list, err)
		}
	}
}

func TestTruncatedCatalogLeavesModelCheckToAgent(t *testing.T) {
	f := newModeledFixture(t)
	f.must("session.create", &apppb.CreateSession{Agent: "gate", Id: sid, Cwd: t.TempDir(), Model: "big"})
	list := []*apppb.Model{{Name: "Default"}}
	for i := range MaxOfferedModels {
		list = append(list, &apppb.Model{Id: fmt.Sprintf("other-%d", i)})
	}
	learning := &coldModelsGate{modeledGate: modeledGate{&gate{}}}
	for _, tc := range []struct {
		name  string
		agent Agent
		size  int
		want  error
	}{
		{"complete", learning, MaxOfferedModels - 1, ErrModelUnavailable},
		{"truncated", learning, len(list), nil},
		{"ordinary agent", f.app.agent("gate"), len(list), ErrModelUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f.app.mu.Lock()
			f.app.models["gate"] = bounded(list[:tc.size])
			f.app.mu.Unlock()
			tr := &turn{agent: tc.agent, ref: SessionRef{ID: sid, Model: "big"}}
			if err := f.app.checkTurnChoice(f.ctx, sid, tr); !errors.Is(err, tc.want) {
				t.Errorf("check = %v, want %v", err, tc.want)
			}
		})
	}
}
