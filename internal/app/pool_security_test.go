package app

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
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

func (g poolGate) Steer(ctx context.Context, s SessionRef, p Prompt) error {
	switch p.Text {
	case "lost receipt":
		g.steered <- p.Text
		return errors.New("private plugin diagnostic")
	case "detach":
		g.steered <- p.Text
		<-ctx.Done()
		return ctx.Err()
	case "destination":
		g.steered <- providerID(s.Provider)
		return nil
	default:
		return g.gate.Steer(ctx, s, p)
	}
}

func TestPoolLostSteeringReceiptPauses(t *testing.T) {
	f, calls := poolFixture(t, nil, false)
	f.must("session.send", send("original"))
	f.started("original")
	f.must("session.send", send("later"))
	f.must("session.send", &apppb.SendMessage{SessionId: sid, Text: "lost receipt", Steer: true, SentId: sentNext})
	f.steered("lost receipt")
	f.waitIdle(sid)
	s := f.session(sid)
	if calls.Load() != 1 || len(f.agent.steered) != 0 || s.GetRetry() != nil || s.GetLastTurn().GetError() != ErrSteerUnconfirmed.Error() {
		t.Fatal("lost receipt retried or exposed diagnostics")
	}
	if queueOf(f.queue(sid)) != "later" || f.turn(1).GetUnconfirmedSteer() == 0 {
		t.Fatal("ambiguous steer became runnable or lost its pending receipt")
	}
	if sent := f.sentMessages(); len(sent) != 1 || sent[0].State != apppb.SentMessage_STATE_UNCONFIRMED || sent[0].Turn != turnID(1) {
		t.Fatal("lost the unconfirmed sender outcome")
	}
}

func TestPoolUnconfirmedSteerSurvivesRestart(t *testing.T) {
	f, calls := poolFixture(t, nil, false)
	f.must("session.send", send("original"))
	f.started("original")
	f.must("session.send", &apppb.SendMessage{SessionId: sid, Text: "detach", Steer: true, SentId: sentNext})
	f.steered("detach")
	if f.turn(1).GetUnconfirmedSteer() == 0 {
		t.Fatal("steering reached agent before durable receipt reservation")
	}
	f.stopWith(ErrDetached)
	f.restart()
	f.started("reattached")
	f.waitIdle(sid)
	if calls.Load() != 1 || len(f.agent.steered) != 0 || len(f.queue(sid)) != 0 || f.session(sid).GetLastTurn().GetError() != ErrSteerUnconfirmed.Error() {
		t.Fatal("restart replayed or forgot an unresolved steer")
	}
}

func TestPoolSteeringDuringMemberCommit(t *testing.T) {
	f, _ := poolFixture(t, nil, false)
	f.must("session.send", send("original"))
	f.started("original")
	a := f.app
	a.mu.Lock()
	active := a.active[sid]
	a.mu.Unlock()
	apply, err := a.nextMember(sid, active)
	if err != nil {
		t.Fatal(err)
	}
	if f.session(sid).Provider != "" || providerID(active.ref.Provider) != pid {
		t.Fatal("expected committed fallback before in-memory handoff")
	}
	f.must("session.send", &apppb.SendMessage{SessionId: sid, Text: "destination", Steer: true})
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		q, err := loadQueue(tx, sid)
		if err != nil {
			return err
		}
		if len(q.index.Steering) != 1 {
			return errors.New("steering left the queue during handoff")
		}
		deliver, err := a.takeSteering(tx, sid, active)
		if deliver != nil {
			deliver(false)
			return errors.New("steering admitted through stale provider")
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	apply()
	if !a.admitAttempt(sid, active, true) {
		t.Fatal("steering reached the previous member")
	}
	f.steered("")
	f.agent.release <- nil
	f.waitIdle(sid)
}

// A turn passed on to another member drops the execution receipt of the one
// before, whose place the next one's takes.
func TestPoolMemberChangeDropsTheReceipt(t *testing.T) {
	f, _ := poolFixture(t, nil, false)
	f.must("session.send", send("original"))
	f.started("original")
	a := f.app
	a.mu.Lock()
	active := a.active[sid]
	active.record.Receipt = "0123456789abcdef:first"
	a.mu.Unlock()
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error { return active.saveRecord(tx, sid) }); err != nil {
		t.Fatal(err)
	}
	apply, err := a.nextMember(sid, active)
	if err != nil {
		t.Fatal(err)
	}
	apply()
	if got := f.turnRecord(sid).GetReceipt(); got != "" {
		t.Fatalf("kept receipt %q", got)
	}
	if !a.admitAttempt(sid, active, true) {
		t.Fatal("the next member was not admitted")
	}
	const next = "0123456789abcdef:second"
	if err := (&output{a: a, id: sid, t: active}).Receipt(next); err != nil {
		t.Fatal(err)
	}
	f.agent.release <- nil
	f.waitIdle(sid)
	if got := f.turnRecord(sid).GetReceipt(); got != next {
		t.Fatalf("ended with receipt %q", got)
	}
}

func TestPoolSteeringWhileWaitingForEarlierWork(t *testing.T) {
	f, calls := poolFixture(t, nil, false)
	f.app.workPoll = time.Second
	f.must("session.send", send("original"))
	f.started("original")
	f.app.mu.Lock()
	active := f.app.active[sid]
	f.app.mu.Unlock()
	before := active.alive.Load()
	f.agent.release <- ErrEarlierWork
	f.eventually("earlier work wait", func() bool { return active.alive.Load() > before })
	f.must("session.send", &apppb.SendMessage{SessionId: sid, Text: "extra", Steer: true})
	f.steered("extra")
	f.agent.release <- nil
	f.waitIdle(sid)
	if calls.Load() != 1 || !strings.Contains(f.session(sid).GetLastTurn().GetError(), "paused") {
		t.Fatal("reissued original prompt after steering while waiting")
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
