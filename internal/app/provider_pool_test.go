package app

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/openvandra/vandra/internal/apppb"
)

type poolGate struct {
	providedGate
	calls     *atomic.Int32
	first     error
	submitted bool
}

func (g poolGate) Turn(ctx context.Context, s SessionRef, p Prompt, out Output) error {
	g.calls.Add(1)
	if s.Provider != nil || p.Text == "hold native" {
		if g.first == nil {
			switch p.Text {
			case "receipt":
				if err := g.write(s, "agent", "request-1", "partial"); err != nil {
					return err
				}
			case "stream":
				if err := out.Live(Live{Item: &apppb.Item{Id: "request-1", Kind: &apppb.Item_Agent{Agent: &apppb.AgentMessage{Text: "partial"}}}}); err != nil {
					return err
				}
			case "call":
				_, _ = out.Call(ctx, "synthetic_missing_tool", nil)
			case "request":
				_ = out.(NativeTurnBinder).BindTurn("request-1")
			case "bind":
				if err := out.Bind("native-test"); err != nil {
					return err
				}
			case "limits":
				if err := out.Limits(nil); err != nil {
					return err
				}
			}
			g.started <- p.Text
			select {
			case <-ctx.Done():
				return ctx.Err()
			case err := <-g.release:
				return err
			}
		}
		if g.submitted {
			out.Submitted()
		}
		return g.first
	}
	return g.gate.Turn(ctx, s, p, out)
}

func (g poolGate) Reattach(context.Context, SessionRef, Output) error {
	g.started <- "reattached"
	return errors.New("429 on reattach")
}

func poolFixture(t *testing.T, first error, submitted bool) (*fixture, *atomic.Int32) {
	calls := new(atomic.Int32)
	path := filepath.Join(t.TempDir(), "keys")
	f := waitModels(t, newFixtureWith(t, func(g *gate) Agent { return poolGate{providedGate{modeledGate{g}}, calls, first, submitted} }, func(a *App) { a.Secrets = path }))
	f.must("provider.save", endpoint("big"))
	f.must("session.create", &apppb.CreateSession{Agent: "gate", Id: sid, Cwd: t.TempDir(), Provider: pid, Model: "big"})
	for _, q := range []string{
		`{"action":"set","pool":"work","agent":"gate","members":["` + pid + `","own"],"policy":"ordered"}`,
		`{"action":"bind","pool":"work","session":"` + sid + `","model":"Big"}`,
	} {
		if _, err := f.app.Control(f.ctx, "providers pools "+q); err != nil {
			t.Fatal(err)
		}
	}
	return f, calls
}

func TestPoolRejectionBeforeExecution(t *testing.T) {
	for _, reason := range []error{ErrBeforeLimited, ErrBeforeNoBalance, ErrBeforeRevoked} {
		t.Run(reason.Error(), func(t *testing.T) {
			f, calls := poolFixture(t, reason, false)
			f.must("session.send", send("once"))
			f.started("once")
			f.agent.release <- nil
			f.waitIdle(sid)
			s := f.session(sid)
			if calls.Load() != 2 || s.GetTurns() != 1 || s.GetModel() != "big" || s.GetProvider() != "" || s.GetLastTurn().GetStatus() != apppb.TurnStatus_TURN_STATUS_COMPLETED {
				t.Fatal("expected one completed turn on the fallback")
			}
		})
	}
}

func TestPoolUncertainOrSubmittedStops(t *testing.T) {
	for _, tc := range []struct {
		err       error
		submitted bool
	}{{ErrBeforeLimited, true}, {errors.New("429 no_balance"), false}, {ErrTransient, false}} {
		t.Run(tc.err.Error(), func(t *testing.T) {
			f, calls := poolFixture(t, tc.err, tc.submitted)
			f.must("session.send", send("do not replay"))
			f.waitIdle(sid)
			s := f.session(sid)
			if calls.Load() != 1 || s.GetRetry() != nil || s.GetLastTurn().GetStatus() != apppb.TurnStatus_TURN_STATUS_FAILED || !strings.Contains(s.GetLastTurn().GetError(), "paused") {
				t.Fatal("uncertain outcome did not pause")
			}
		})
	}
}

func TestPoolExhaustionDoesNotRestart(t *testing.T) {
	f, calls := poolFixture(t, ErrBeforeLimited, false)
	q := `providers pools {"action":"set","pool":"work","agent":"gate","members":["` + pid + `"],"policy":"ordered"}`
	if _, err := f.app.Control(f.ctx, q); err != nil {
		t.Fatal(err)
	}
	f.must("session.send", send("exhausted"))
	f.waitIdle(sid)
	s := f.session(sid)
	if calls.Load() != 1 || s.GetRetry() != nil || !strings.Contains(s.GetLastTurn().GetError(), "no eligible") {
		t.Fatal("exhausted pool retried or lost its reason")
	}
}

func TestPoolAmbiguousModel(t *testing.T) {
	routes := []poolMember{{Models: []*apppb.Model{{Id: "one", Name: "Bright"}, {Id: "two", Name: "Bright"}}}}
	if _, err := poolModel(routes, "bright"); err == nil || !strings.Contains(err.Error(), "one, two") {
		t.Fatal("missing canonical choices")
	}
	if got, err := poolModel(routes, "two"); err != nil || got != "two" {
		t.Fatal("exact model rejected")
	}
}
