package app

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func (f *fixture) restrict(allowed ...apppb.AgentUse) {
	f.t.Helper()
	err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		row, err := loadAgent(tx, "gate")
		if err != nil {
			return err
		}
		row.Restrictions = &apppb.AgentRestrictions{Restricted: true, Allowed: allowed, Reason: "a personal account"}
		return putAgent(tx, "gate", row)
	})
	if err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) submitAs(m *apppb.QueuedMessage) error {
	return f.srv.Update(f.ctx, func(tx state.Tx) error {
		s, err := loadSession(tx, sid)
		if err != nil {
			return err
		}
		changed, err := f.app.submit(tx, s, m, false)
		if err != nil || !changed {
			return err
		}
		return saveSession(tx, s)
	})
}

func TestARestrictedAgentRunsOnlyTheUsesItsAccountAllows(t *testing.T) {
	f := newFixture(t)
	create(f)
	f.restrict(apppb.AgentUse_AGENT_USE_PERSON)
	for name, m := range map[string]*apppb.QueuedMessage{
		"another session's": {Text: "x", Messages: []string{"m1"}},
		"a guest's":         {Text: "x", Guest: &apppb.Guest{}},
		"the Node's resume": {Text: "x", Retry: 1},
	} {
		var rej *state.Rejection
		if err := f.submitAs(m); !errors.As(err, &rej) || rej.Code != "forbidden" || !strings.Contains(rej.Message, "a personal account") {
			t.Fatalf("%s message: %v", name, err)
		}
	}
	f.must("session.send", send("hello"))
	f.started("hello")
	f.agent.release <- nil
	f.waitIdle(sid)
}

func TestARestrictedAgentWhoseAccountIsUnknownRunsNothing(t *testing.T) {
	f := newFixture(t)
	create(f)
	f.restrict()
	f.reject("forbidden", "session.send", send("hello"))
}

func TestQueuedWorkIsCheckedAgainWhenItsTurnComes(t *testing.T) {
	f := newFixture(t)
	create(f)
	f.must("session.send", send("one"))
	f.started("one")
	f.must("session.send", send("two"))
	// Signed in with another account meanwhile.
	f.restrict()
	f.agent.release <- nil
	for !strings.Contains(f.lastTurn(sid), "does not allow") {
		if f.ctx.Err() != nil {
			t.Fatalf("last turn %s", f.lastTurn(sid))
		}
		time.Sleep(time.Millisecond)
	}
	select {
	case got := <-f.agent.started:
		t.Fatalf("a queued turn the account no longer allows ran: %q", got)
	default:
	}
}

// accountGate says how it signs in once told what restrictions to say.
type accountGate struct {
	*gate
	report chan *apppb.AgentRestrictions
}

func (accountGate) RestrictsUses() {}

func (g accountGate) Account(ctx context.Context) (*apppb.AgentAccount, *apppb.AgentRestrictions, error) {
	select {
	case r := <-g.report:
		return &apppb.AgentAccount{Label: "Personal"}, r, nil
	case <-ctx.Done():
		return nil, nil, ctx.Err()
	}
}

func TestNoTurnStartsBeforeTheAgentFirstSaysWhatItsAccountAllows(t *testing.T) {
	report := make(chan *apppb.AgentRestrictions)
	f := newFixtureWith(t, func(g *gate) Agent { return accountGate{g, report} })
	create(f)
	// Another session's agent asks before the account has said anything.
	if err := f.submitAs(&apppb.QueuedMessage{Text: "from an agent", Messages: []string{"m1"}}); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-f.agent.started:
		t.Fatalf("a turn ran before the account said what it allows: %q", got)
	case <-time.After(50 * time.Millisecond):
	}
	report <- &apppb.AgentRestrictions{Restricted: true, Allowed: []apppb.AgentUse{apppb.AgentUse_AGENT_USE_PERSON}, Reason: "a personal account"}
	for !strings.Contains(f.lastTurn(sid), "does not allow") {
		if f.ctx.Err() != nil {
			t.Fatalf("last turn %s", f.lastTurn(sid))
		}
		time.Sleep(time.Millisecond)
	}
	f.must("session.send", send("hello"))
	f.started("hello")
	f.agent.release <- nil
	f.waitIdle(sid)
}

// switchingGate says it signs in as current says now.
type switchingGate struct {
	*gate
	current *atomic.Pointer[apppb.AgentRestrictions]
}

func (g switchingGate) Account(context.Context) (*apppb.AgentAccount, *apppb.AgentRestrictions, error) {
	return &apppb.AgentAccount{Label: "Probed"}, g.current.Load(), nil
}

func TestAnAccountChangedAfterATurnReportedOneRestrictsTheAgent(t *testing.T) {
	current := &atomic.Pointer[apppb.AgentRestrictions]{}
	f := newFixtureWith(t, func(g *gate) Agent { return switchingGate{g, current} })
	// The fixture's probe and turn deliberately report different accounts.
	// Finish the startup probe before the turn can replace its account.
	select {
	case <-f.app.queueAccountProbe("gate"):
	case <-f.ctx.Done():
		t.Fatal("initial account probe did not finish")
	}
	create(f)
	f.must("session.send", send("hello"))
	f.started("hello")
	// The turn says which account it runs with.
	o := &output{a: f.app, id: sid, t: &turn{ctx: f.ctx}}
	if err := o.Account(&apppb.AgentAccount{Label: "API key"}, nil); err != nil {
		t.Fatal(err)
	}
	limitsMust(t, o.Limits([]*apppb.LimitWindow{testWindow("weekly")}))
	if f.rows(limits)["home:gate"] == nil {
		t.Fatal("turn did not report a plan")
	}
	f.agent.release <- nil
	f.waitIdle(sid)
	// Signed in with a personal account outside Vandra since.
	current.Store(&apppb.AgentRestrictions{Restricted: true, Allowed: []apppb.AgentUse{apppb.AgentUse_AGENT_USE_PERSON}})
	select {
	case <-f.app.queueAccountProbe("gate"):
	case <-f.ctx.Done():
		t.Fatal("account refresh did not finish")
	}
	var rej *state.Rejection
	if err := f.submitAs(&apppb.QueuedMessage{Text: "x", Messages: []string{"m1"}}); !errors.As(err, &rej) || rej.Code != "forbidden" {
		t.Fatalf("another agent's turn on a personal account: %v", err)
	}
	if f.rows(limits)["home:gate"] != nil {
		t.Fatal("later probe retained the turn's plan")
	}
	if label := f.agentRow("gate").GetAccount().GetLabel(); label != "Probed" {
		t.Fatalf("the later probe left the displayed account at %q", label)
	}
}

// startReportingGate says, as its turn starts, that it signs in as
// started says, and goes on only if that is allowed.
type startReportingGate struct {
	*gate
	started *apppb.AgentRestrictions
}

func (g startReportingGate) Account(context.Context) (*apppb.AgentAccount, *apppb.AgentRestrictions, error) {
	// What it kept from before says nothing restricts it.
	return &apppb.AgentAccount{Label: "Enterprise"}, nil, nil
}

func (g startReportingGate) Turn(ctx context.Context, s SessionRef, p Prompt, out Output) error {
	if err := out.Account(&apppb.AgentAccount{Label: "Personal"}, g.started); err != nil {
		return err
	}
	return g.gate.Turn(ctx, s, p, out)
}

func TestATurnItsAccountForbidsAsItStartsGoesNoFurther(t *testing.T) {
	personal := &apppb.AgentRestrictions{Restricted: true, Allowed: []apppb.AgentUse{apppb.AgentUse_AGENT_USE_PERSON}, Reason: "a personal account"}
	f := newFixtureWith(t, func(g *gate) Agent { return startReportingGate{g, personal} })
	create(f)
	if err := f.submitAs(&apppb.QueuedMessage{Text: "from an agent", Messages: []string{"m1"}}); err != nil {
		t.Fatal(err)
	}
	for !strings.Contains(f.lastTurn(sid), "does not allow") {
		if f.ctx.Err() != nil {
			t.Fatalf("last turn %s", f.lastTurn(sid))
		}
		time.Sleep(time.Millisecond)
	}
	select {
	case got := <-f.agent.started:
		t.Fatalf("the prompt went on after the account refused it: %q", got)
	default:
	}
	// A person's turn it allows goes on.
	f.must("session.send", send("hello"))
	f.started("hello")
	f.agent.release <- nil
	f.waitIdle(sid)
}

// unprobedGate cannot say how it signs in; its account may restrict it.
type unprobedGate struct{ *gate }

func (unprobedGate) RestrictsUses() {}

func (unprobedGate) Account(context.Context) (*apppb.AgentAccount, *apppb.AgentRestrictions, error) {
	return nil, nil, errors.New("the account could not be read")
}

// signedOutGate reads as signed out, and its account restricts nothing.
type signedOutGate struct{ *gate }

func (signedOutGate) Account(context.Context) (*apppb.AgentAccount, *apppb.AgentRestrictions, error) {
	return nil, nil, ErrSignedOut
}

func TestAnAgentWhoseAccountRestrictsNothingNeverWaitsForIt(t *testing.T) {
	f := newFixtureWith(t, func(g *gate) Agent { return signedOutGate{g} })
	create(f)
	if err := f.submitAs(&apppb.QueuedMessage{Text: "from an agent", Messages: []string{"m1"}}); err != nil {
		t.Fatal(err)
	}
	f.started("from an agent")
	f.agent.release <- nil
	f.waitIdle(sid)
}

func TestAPersonsTurnNeverWaitsForTheAccountButAnAgentsDoes(t *testing.T) {
	f := newFixtureWith(t, func(g *gate) Agent { return unprobedGate{g} })
	create(f)
	f.must("session.send", send("hello"))
	f.started("hello")
	f.agent.release <- nil
	f.waitIdle(sid)
	if err := f.submitAs(&apppb.QueuedMessage{Text: "from an agent", Messages: []string{"m1"}}); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-f.agent.started:
		t.Fatalf("another agent's turn ran on an account not known: %q", got)
	case <-time.After(50 * time.Millisecond):
	}
}

// unprobedProvidedGate cannot say how it signs in, and can use providers.
type unprobedProvidedGate struct{ providedGate }

func (unprobedProvidedGate) Account(context.Context) (*apppb.AgentAccount, *apppb.AgentRestrictions, error) {
	return nil, nil, errors.New("the account could not be read")
}

func TestASessionOnAProviderRunsWhatItsAgentsOwnAccountWouldNot(t *testing.T) {
	secrets := filepath.Join(t.TempDir(), "secrets")
	f := waitModels(t, newFixtureWith(t, func(g *gate) Agent { return unprobedProvidedGate{providedGate{modeledGate{g}}} }, func(a *App) { a.Secrets = secrets }))
	f.must("provider.save", endpoint())
	f.must("session.create", &apppb.CreateSession{Agent: "gate", Id: sid, Title: "t", Cwd: t.TempDir(), Provider: pid, Model: "big"})
	f.restrict(apppb.AgentUse_AGENT_USE_PERSON)
	if err := f.submitAs(&apppb.QueuedMessage{Text: "from an agent", Messages: []string{"m1"}}); err != nil {
		t.Fatal(err)
	}
	f.started("from an agent")
	f.agent.release <- nil
	f.waitIdle(sid)
	// Back on its own account, the same message is refused.
	f.must("session.update", &apppb.UpdateSession{SessionId: sid, Provider: proto.String(""), Model: proto.String(""), Effort: proto.String("")})
	var rej *state.Rejection
	if err := f.submitAs(&apppb.QueuedMessage{Text: "again", Messages: []string{"m2"}}); !errors.As(err, &rej) || rej.Code != "forbidden" {
		t.Fatalf("on its own account: %v", err)
	}
}
