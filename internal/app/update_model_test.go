package app

import (
	"testing"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func TestSessionUpdateSwitchesToExit(t *testing.T) {
	f, _, _, _ := newNodeFixtures(t, withBridges(t))
	p := addRouterExit(t, exitHost(t), f)
	f.app.mu.Lock()
	f.app.models["gate"] = []*apppb.Model{{Id: "local", Efforts: []*apppb.Effort{{Id: "high"}}}, {Id: "claude-x"}}
	f.app.mu.Unlock()
	f.must("session.update", &apppb.UpdateSession{SessionId: sidA, Model: proto.String("local"), Effort: proto.String("high")})
	f.call(sidA, "session_update", map[string]any{"provider": p.Id})
	if s := f.session(sidA); s.Provider != p.Id || s.Model != "synthetic-model" || s.Effort != "" {
		t.Fatalf("unexpected Exit choice %q %q %q", s.Provider, s.Model, s.Effort)
	}
	f.must("session.update", &apppb.UpdateSession{SessionId: sidA, Provider: proto.String(""), Model: proto.String("claude-x")})
	f.must("session.update", &apppb.UpdateSession{SessionId: sidA, Provider: &p.Id})
	if s := f.session(sidA); s.Provider != p.Id || s.Model != "claude-x" {
		t.Fatal("lost a compatible model on switch")
	}
}

func TestSessionUpdateRejectsUnavailableExit(t *testing.T) {
	host := exitHost(t)
	w := syntheticWindow("five_hour", "gate")
	w.UsedFraction = proto.Float64(1)
	limitsMust(t, host.srv.Update(host.ctx, func(tx state.Tx) error {
		return observeLimits(tx, "gate", nil, "", []*apppb.LimitWindow{w})
	}))
	f, _, _, _ := newNodeFixtures(t, withBridges(t))
	p := addRouterExit(t, host, f)
	change := &apppb.UpdateSession{SessionId: sidA, Provider: &p.Id}
	f.reject("unavailable", "session.update", change)
	if s := f.session(sidA); s.Provider != "" {
		t.Fatal("switched to an exhausted Exit")
	}
}

func TestExitSwitchRequiresAvailableGrant(t *testing.T) {
	f, _, _, _ := newNodeFixtures(t, withBridges(t))
	p := addRouterExit(t, exitHost(t), f)
	change := &apppb.UpdateSession{SessionId: sidA, Provider: &p.Id}
	f.app.exitOff.Store(true)
	f.reject("unavailable", "session.update", change)
	f.app.exitOff.Store(false)
	for _, status := range []string{"expired", "revoked", ""} {
		limitsMust(t, f.srv.Update(f.ctx, func(tx state.Tx) error {
			return putMessage(tx, sharePrivate, "exit-usage/"+p.ExitId, &apppb.ExitStatus{Id: p.ExitId, Reachability: status})
		}))
		if status == "" {
			f.app.exitFailing(p.ExitId)
		}
		f.reject("unavailable", "session.update", change)
	}
	if s := f.session(sidA); s.Provider != "" {
		t.Fatal("unavailable Exit replaced the session provider")
	}
}

func TestExitSwitchChecksSelectedModelQuota(t *testing.T) {
	host := exitHost(t)
	host.app.mu.Lock()
	host.app.models["gate"] = []*apppb.Model{{Id: "opus", Resolved: "claude-opus"}, {Id: "sonnet"}}
	host.app.mu.Unlock()
	w := syntheticWindow("seven_day_opus", "gate")
	w.Kind, w.Status, w.UsedFraction = apppb.LimitKind_LIMIT_KIND_MODEL_WEEK, apppb.LimitStatus_LIMIT_STATUS_REACHED, nil
	limitsMust(t, host.srv.Update(host.ctx, func(tx state.Tx) error {
		return observeLimits(tx, "gate", nil, "", []*apppb.LimitWindow{w})
	}))
	f, _, _, _ := newNodeFixtures(t, withBridges(t))
	p := addRouterExit(t, host, f)
	f.reject("unavailable", "session.update", &apppb.UpdateSession{SessionId: sidA, Provider: &p.Id, Model: proto.String("opus")})
	f.must("session.update", &apppb.UpdateSession{SessionId: sidA, Provider: &p.Id, Model: proto.String("sonnet")})
}
