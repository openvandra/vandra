package app

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
)

const bindWork = `providers pools {"action":"bind","pool":"work","session":"` + sid + `","model":"big"}`
const unbindWork = `providers pools {"action":"unbind","session":"` + sid + `"}`
const setWork = `providers pools {"action":"set","pool":"work","agent":"gate","members":["` + pid + `","own"],"policy":"ordered"}`
const ownWork = `providers pools {"action":"set","pool":"work","agent":"gate","members":["own"],"policy":"ordered"}`

func poolCommand(t *testing.T, f *fixture, q string) {
	t.Helper()
	if _, err := f.app.Control(f.ctx, q); err != nil {
		t.Fatal(err)
	}
}

func TestPoolControlCannotExpandEgress(t *testing.T) {
	f := newProvidedFixture(t)
	f.must("provider.save", endpoint("big"))
	create(f)
	poolCommand(t, f, setWork)
	if _, err := f.app.Control(f.ctx, bindWork); err == nil {
		t.Fatal("bound a new destination")
	}
	poolCommand(t, f, ownWork)
	poolCommand(t, f, bindWork)
	if _, err := f.app.Control(f.ctx, setWork); err == nil {
		t.Fatal("expanded a bound pool")
	}
	poolCommand(t, f, strings.Replace(ownWork, "ordered", "remaining", 1))
	poolCommand(t, f, unbindWork)
	poolCommand(t, f, setWork)
	if _, err := f.app.Control(f.ctx, bindWork); err == nil {
		t.Fatal("rebind inherited authorization for an added destination")
	}
	seen := map[string]bool{}
	for k, b := range f.rows(sharePrivate) {
		if !strings.HasPrefix(k, "pool-change/") {
			continue
		}
		var event poolChange
		if err := json.Unmarshal(b, &event); err != nil {
			t.Fatal(err)
		}
		if slices.Contains(event.Sessions, sid) {
			if event.UID != os.Geteuid() || event.Pool != "work" || !slices.Equal(event.Members, []string{"own"}) {
				t.Fatal("incorrect pool audit")
			}
			seen[event.Action] = true
		}
	}
	if !seen["bind"] || !seen["unbind"] || !seen["set"] {
		t.Fatal("missing local authorization audit")
	}
}

func TestPoolRejectsIncompatibleSession(t *testing.T) {
	for _, kind := range []string{"router", "elsewhere", "terminal", "bridge"} {
		t.Run(kind, func(t *testing.T) {
			f := newProvidedFixture(t)
			create(f)
			poolCommand(t, f, ownWork)
			if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
				s, err := loadSession(tx, sid)
				if err != nil {
					return err
				}
				switch kind {
				case "router":
					s.Router = "route"
				case "elsewhere":
					s.Elsewhere = &apppb.Elsewhere{}
				case "terminal":
					s.NativeTerminal = true
				case "bridge":
					s.Provider = pid
					if err := tx.Put(providers, pid, mustMarshal(&apppb.Provider{Id: pid, Kind: apppb.ProviderKind_PROVIDER_KIND_BRIDGE})); err != nil {
						return err
					}
				}
				return saveSession(tx, s)
			}); err != nil {
				t.Fatal(err)
			}
			if _, err := f.app.Control(f.ctx, bindWork); err == nil {
				t.Fatal("incompatible session bound")
			}
		})
	}
}

func replacePoolMemberWithBridge(t *testing.T, f *fixture) {
	t.Helper()
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		return tx.Put(providers, pid, mustMarshal(&apppb.Provider{Id: pid, Kind: apppb.ProviderKind_PROVIDER_KIND_BRIDGE, Dialects: []string{dResponses}}))
	}); err != nil {
		t.Fatal(err)
	}
}

func TestPoolRejectsBridgeAtFailover(t *testing.T) {
	f, calls := poolFixture(t, nil, false)
	poolCommand(t, f, strings.Replace(setWork, `"`+pid+`","own"`, `"own","`+pid+`"`, 1))
	f.must("session.send", send("hold native"))
	f.started("hold native")
	if f.session(sid).GetProvider() != "" {
		t.Fatal("native admission did not start first")
	}
	replacePoolMemberWithBridge(t, f)
	f.agent.release <- ErrBeforeRevoked
	f.waitIdle(sid)
	s := f.session(sid)
	if calls.Load() != 1 || s.GetProvider() != "" || s.GetRetry() != nil || s.GetLastTurn().GetStatus() != apppb.TurnStatus_TURN_STATUS_FAILED {
		t.Fatal("tried a member that became a bridge during native admission")
	}
}

func TestPoolRechecksMemberKind(t *testing.T) {
	f, calls := poolFixture(t, nil, false)
	replacePoolMemberWithBridge(t, f)
	if _, err := f.app.Control(f.ctx, setWork); err == nil {
		t.Fatal("bridge accepted")
	}
	f.must("session.send", send("native"))
	f.started("native")
	f.agent.release <- nil
	f.waitIdle(sid)
	if calls.Load() != 1 || f.session(sid).GetProvider() != "" {
		t.Fatal("selected a bridge")
	}
}

func TestPoolCannotFollowReplacementEndpoint(t *testing.T) {
	f, calls := poolFixture(t, nil, false)
	replacement := endpoint("big")
	replacement.Target = manualTarget("https://other.example/", apppb.BaseMode_BASE_MODE_ROOT)
	f.must("provider.save", replacement)
	f.must("session.send", send("native"))
	f.started("native")
	f.agent.release <- nil
	f.waitIdle(sid)
	if calls.Load() != 1 || f.session(sid).GetProvider() != "" {
		t.Fatal("a reused provider id authorized a different destination")
	}
}

func TestPoolChangeOrActivityStopsReplay(t *testing.T) {
	for _, action := range []string{"members", "policy", "steer", "bind", "limits", "cancel", "receipt", "stream", "call", "request"} {
		t.Run(action, func(t *testing.T) {
			f, calls := poolFixture(t, nil, false)
			f.must("session.send", send(action))
			f.started(action)
			switch action {
			case "members":
				poolCommand(t, f, ownWork)
			case "policy":
				poolCommand(t, f, strings.Replace(setWork, "ordered", "remaining", 1))
				poolCommand(t, f, setWork)
			case "steer":
				f.must("session.send", &apppb.SendMessage{SessionId: sid, Text: "extra", Steer: true})
				f.steered("extra")
			case "cancel":
				f.must("turn.cancel", &apppb.CancelTurn{SessionId: sid})
			}
			if action != "cancel" {
				f.agent.release <- ErrBeforeLimited
			}
			f.waitIdle(sid)
			s := f.session(sid)
			if calls.Load() != 1 || s.GetRetry() != nil || s.GetProvider() != pid {
				t.Fatal("retried after " + action)
			}
			if action != "cancel" && !strings.Contains(s.GetLastTurn().GetError(), "paused") {
				t.Fatal("missing pause reason")
			}
		})
	}
}

func TestPoolRestartDoesNotReplay(t *testing.T) {
	f, calls := poolFixture(t, nil, false)
	f.must("session.send", send("bind"))
	f.started("bind")
	poolCommand(t, f, unbindWork)
	f.stopWith(ErrDetached)
	f.restart()
	f.started("reattached")
	f.waitIdle(sid)
	s := f.session(sid)
	if calls.Load() != 1 || s.GetTurns() != 1 || s.GetRetry() != nil || s.GetProvider() != pid || s.GetLastTurn().GetStatus() != apppb.TurnStatus_TURN_STATUS_FAILED {
		t.Fatal("restart scheduled another attempt")
	}
	if !strings.Contains(s.GetLastTurn().GetError(), "paused") || strings.Contains(s.GetLastTurn().GetError(), "429") {
		t.Fatal("lost the pool pause reason or exposed the agent diagnostic")
	}
}

func TestPoolRestartCannotFollowReplacement(t *testing.T) {
	for _, kind := range []string{"bridge", "endpoint"} {
		t.Run(kind, func(t *testing.T) {
			f, calls := poolFixture(t, nil, false)
			f.must("session.send", send("bind"))
			f.started("bind")
			if kind == "bridge" {
				replacePoolMemberWithBridge(t, f)
			} else {
				replacement := endpoint("big")
				replacement.Target = manualTarget("https://other.example/", apppb.BaseMode_BASE_MODE_ROOT)
				f.must("provider.save", replacement)
			}
			f.stopWith(ErrDetached)
			f.restart()
			f.waitIdle(sid)
			s := f.session(sid)
			if calls.Load() != 1 || s.GetTurns() != 1 || s.GetRetry() != nil || s.GetLastTurn().GetStatus() != apppb.TurnStatus_TURN_STATUS_INTERRUPTED || !strings.Contains(s.GetLastTurn().GetError(), "paused") {
				t.Fatal("restart followed an unsafe provider or replayed the input")
			}
		})
	}
}
