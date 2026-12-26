package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

type accountedGate struct {
	*gate
	account func(context.Context) (*apppb.AgentAccount, error)
}

func (g accountedGate) Account(ctx context.Context) (*apppb.AgentAccount, *apppb.AgentRestrictions, error) {
	account, err := g.account(ctx)
	return account, nil, err
}

func (a *App) probeAccounts(ctx context.Context) {
	a.turns.Go(func() {
		for _, gen := range a.gens.all() {
			a.probeAccount(ctx, gen)
		}
	})
}

// An account asked ahead of the others is the next one probed, so a
// sign-in does not wait behind every agent already queued.
func TestAnAccountProbeAskedAheadComesFirst(t *testing.T) {
	a := New()
	a.queueAccountProbe("alpha")
	a.queueAccountProbe("beta")
	a.queueAccountProbeAhead("beta")
	if id, _ := a.takeAccountProbe(); id != "beta" {
		t.Fatalf("first probe %q, want beta", id)
	}
	if id, _ := a.takeAccountProbe(); id != "alpha" {
		t.Fatalf("second probe %q, want alpha", id)
	}
	if id, done := a.takeAccountProbe(); id != "" || done != nil {
		t.Fatalf("third probe %q, want none", id)
	}
}

func accountApp(t *testing.T, fetch func(context.Context) (*apppb.AgentAccount, error)) (*App, *state.MemStore, context.CancelFunc) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	store := memStore()
	a := New(Offered{ID: "gate", Name: "Gate", Agent: accountedGate{gate: &gate{}, account: fetch}})
	srv := openState(a, store)
	// Its feeds' sweeper runs until it closes, inside a test's bubble too.
	t.Cleanup(func() { _ = srv.Close() })
	if err := a.publishAgents(ctx); err != nil {
		t.Fatal(err)
	}
	a.probeAccounts(ctx)
	return a, store, cancel
}

func TestAccountProbePublishesOnceOutsideTransaction(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ready := make(chan struct{})
		var calls atomic.Int64
		want := &apppb.AgentAccount{Label: "Test plan", Email: "gardener@example.invalid"}
		a, _, cancel := accountApp(t, func(ctx context.Context) (*apppb.AgentAccount, error) {
			calls.Add(1)
			<-ready
			return want, nil
		})
		defer func() { cancel(); a.turns.Wait() }()
		synctest.Wait()
		// A blocked probe must not hold the store's write transaction.
		if err := a.publishAgents(context.Background()); err != nil {
			t.Fatal(err)
		}
		close(ready)
		synctest.Wait()
		page := readAgentCommands(t, a, 0)
		agent := &apppb.Agent{}
		if err := proto.Unmarshal(page.Rows[0].Data, agent); err != nil {
			t.Fatal(err)
		}
		if !proto.Equal(agent.GetAccount(), want) {
			t.Fatalf("account %v", agent.GetAccount())
		}
		time.Sleep(24 * time.Hour)
		synctest.Wait()
		if calls.Load() != 1 {
			t.Fatalf("probe calls %d", calls.Load())
		}
		// Catalog refreshes must preserve the account.
		if err := a.publishAgents(context.Background()); err != nil {
			t.Fatal(err)
		}
		page = readAgentCommands(t, a, 0)
		if err := proto.Unmarshal(page.Rows[0].Data, agent); err != nil {
			t.Fatal(err)
		}
		if !proto.Equal(agent.GetAccount(), want) {
			t.Fatalf("refresh lost account %v", agent.GetAccount())
		}
	})
}

func TestAccountProbeFailureTimeoutAndCancellation(t *testing.T) {
	for _, mode := range []string{"failure", "signed out", "timeout", "cancel"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var got error
				var calls int
				a, _, cancel := accountApp(t, func(ctx context.Context) (*apppb.AgentAccount, error) {
					calls++
					if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) != offerTimeout {
						t.Error("missing probe timeout")
					}
					switch mode {
					case "failure":
						return nil, errors.New("unavailable")
					case "signed out":
						return nil, ErrSignedOut
					}
					<-ctx.Done()
					got = ctx.Err()
					return nil, got
				})
				defer func() { cancel(); a.turns.Wait() }()
				synctest.Wait()
				if mode == "cancel" {
					cancel()
				} else {
					time.Sleep(offerTimeout)
				}
				synctest.Wait()
				if mode == "timeout" && !errors.Is(got, context.DeadlineExceeded) || mode == "cancel" && !errors.Is(got, context.Canceled) {
					t.Fatalf("error %v", got)
				}
				time.Sleep(time.Hour)
				synctest.Wait()
				if calls != 1 {
					t.Fatalf("retried failed probe %d times", calls)
				}
				page := readAgentCommands(t, a, 0)
				agent := &apppb.Agent{}
				if err := proto.Unmarshal(page.Rows[0].Data, agent); err != nil {
					t.Fatal(err)
				}
				if agent.GetAccount() != nil {
					t.Fatalf("failed probe account %v", agent.GetAccount())
				}
				// A cancelled probe found nothing: the agent stays unchecked.
				want := map[string]apppb.AgentState{
					"failure": apppb.AgentState_AGENT_STATE_FAILED, "signed out": apppb.AgentState_AGENT_STATE_SIGNED_OUT,
					"timeout": apppb.AgentState_AGENT_STATE_FAILED, "cancel": apppb.AgentState_AGENT_STATE_UNSPECIFIED,
				}[mode]
				if agent.GetState() != want || (mode == "failure") != (agent.GetProblem() == "unavailable") {
					t.Fatalf("state %v, problem %q", agent.GetState(), agent.GetProblem())
				}
			})
		})
	}
}

func TestAccountReportsReplaceAndSkipUnchanged(t *testing.T) {
	f := newFixture(t)
	create(f)
	o := &output{a: f.app, id: sid, t: &turn{ctx: f.ctx}}
	for _, account := range []*apppb.AgentAccount{
		{Label: "Test plan", Email: "gardener@example.invalid"},
		{Label: "Another plan", Email: "gardener@example.invalid"},
		nil,
	} {
		if err := o.Account(account, nil); err != nil {
			t.Fatal(err)
		}
		page := readAgentCommands(t, f.app, 0)
		agent := &apppb.Agent{}
		if err := proto.Unmarshal(page.Rows[0].Data, agent); err != nil {
			t.Fatal(err)
		}
		if !proto.Equal(agent.GetAccount(), account) {
			t.Fatalf("account %v, want %v", agent.GetAccount(), account)
		}
		// Count writes on the report alone: the Node's own loops also write agents.
		puts := 0
		err := f.app.srv.Update(f.ctx, func(tx state.Tx) error {
			return saveAccount(countingTx{tx, &puts}, "gate", account, nil)
		})
		if err != nil || puts != 0 {
			t.Fatalf("unchanged account wrote %d times, error %v", puts, err)
		}
	}
	cancelCtx, cancel := context.WithCancel(f.ctx)
	cancel()
	o.t.ctx = cancelCtx
	if err := o.Account(&apppb.AgentAccount{Label: "After cancellation"}, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("error %v", err)
	}
	a := &apppb.Agent{}
	if proto.Unmarshal(f.rows(agents)["gate"], a) != nil || a.GetAccount() != nil {
		t.Fatal("cancelled report wrote account")
	}
}

func TestAccountTextIsBounded(t *testing.T) {
	f := newFixture(t)
	create(f)
	o := &output{a: f.app, id: sid, t: &turn{ctx: f.ctx}}
	account := &apppb.AgentAccount{Label: strings.Repeat("x", 1000), Email: strings.Repeat("y", 1000)}
	if err := o.Account(account, nil); err != nil {
		t.Fatal(err)
	}
	agent := &apppb.Agent{}
	if err := proto.Unmarshal(f.rows(agents)["gate"], agent); err != nil {
		t.Fatal(err)
	}
	if len(agent.GetAccount().GetLabel()) != maxModelText || len(agent.GetAccount().GetEmail()) != maxModelText || len(account.GetLabel()) != 1000 {
		t.Fatalf("bounded account %v", agent.GetAccount())
	}
	// Count writes on the report alone: the Node's own loops also write agents.
	puts := 0
	err := f.app.srv.Update(f.ctx, func(tx state.Tx) error {
		return saveAccount(countingTx{tx, &puts}, "gate", account, nil)
	})
	if err != nil || puts != 0 {
		t.Fatalf("unchanged bounded report wrote %d times, error %v", puts, err)
	}
}

// An account report's restrictions are the agent's, kept to the uses
// there are, each once; a later report without them lifts them.
func TestAnAccountReportSetsTheAgentsRestrictions(t *testing.T) {
	f := newFixture(t)
	create(f)
	o := &output{a: f.app, id: sid, t: &turn{ctx: f.ctx}}
	account := &apppb.AgentAccount{Label: "Personal"}
	reported := &apppb.AgentRestrictions{Restricted: true, Reason: strings.Repeat("r", 1000), Allowed: []apppb.AgentUse{
		apppb.AgentUse_AGENT_USE_PERSON, apppb.AgentUse_AGENT_USE_PERSON, apppb.AgentUse(99), apppb.AgentUse_AGENT_USE_UNSPECIFIED,
	}}
	saved := func() *apppb.AgentRestrictions {
		agent := &apppb.Agent{}
		if err := proto.Unmarshal(f.rows(agents)["gate"], agent); err != nil {
			t.Fatal(err)
		}
		return agent.GetRestrictions()
	}
	if err := o.Account(account, reported); err != nil {
		t.Fatal(err)
	}
	if r := saved(); !r.GetRestricted() || len(r.GetReason()) != maxModelText || !slices.Equal(r.GetAllowed(), []apppb.AgentUse{apppb.AgentUse_AGENT_USE_PERSON}) {
		t.Fatalf("restrictions %v", r)
	}
	// Publishing the agents again keeps them.
	if err := f.app.publishAgents(f.ctx); err != nil {
		t.Fatal(err)
	}
	if r := saved(); !r.GetRestricted() {
		t.Fatalf("republished restrictions %v", r)
	}
	if err := o.Account(account, nil); err != nil {
		t.Fatal(err)
	}
	if r := saved(); r != nil {
		t.Fatalf("restrictions %v", r)
	}
}

func TestSessionReportTakesPrecedenceOverSlowerStartupProbe(t *testing.T) {
	for _, account := range []*apppb.AgentAccount{{Label: "Current plan"}, nil} {
		synctest.Test(t, func(t *testing.T) {
			ready := make(chan struct{})
			a, _, cancel := accountApp(t, func(context.Context) (*apppb.AgentAccount, error) {
				<-ready
				return &apppb.AgentAccount{Label: "Old plan"}, nil
			})
			defer func() { cancel(); a.turns.Wait() }()
			synctest.Wait()
			ctx := context.Background()
			if err := a.srv.Update(ctx, func(tx state.Tx) error {
				return saveSession(tx, &apppb.Session{Id: "s", Agent: "gate"})
			}); err != nil {
				t.Fatal(err)
			}
			out := &output{a: a, id: "s", t: &turn{ctx: ctx}}
			if err := out.Account(account, nil); err != nil {
				t.Fatal(err)
			}
			close(ready)
			synctest.Wait()
			page := readAgentCommands(t, a, 0)
			agent := &apppb.Agent{}
			if err := proto.Unmarshal(page.Rows[0].Data, agent); err != nil {
				t.Fatal(err)
			}
			if !proto.Equal(agent.GetAccount(), account) {
				t.Fatalf("startup replaced session account with %v", agent.GetAccount())
			}
			if account != nil {
				limitsMust(t, out.Limits([]*apppb.LimitWindow{testWindow("weekly")}))
				a.probeAccount(ctx, a.gens.currentOf("gate"))
				if _, ok, err := a.srv.Get(ctx, limits, "home:gate"); err != nil || ok {
					t.Fatalf("later probe retained previous plan: %v %v", ok, err)
				}
			}
		})
	}
}

type countingTx struct {
	state.Tx
	puts *int
}

func (c countingTx) Put(collection, id string, data []byte) error {
	*c.puts++
	return c.Tx.Put(collection, id, data)
}

// A turn the agent's own configuration could not run for want of signing
// in marks the agent signed out, so that it is no longer offered.
func TestATurnNotSignedInMarksTheAgent(t *testing.T) {
	f := newFixture(t)
	create(f)
	limitsMust(t, f.app.bridgeLimits("gate", nil)(f.ctx, []*apppb.LimitWindow{testWindow("weekly")}))
	if f.rows(limits)["home:gate"] == nil {
		t.Fatal("missing initial plan")
	}
	f.must("session.send", send("signed-out"))
	f.started("signed-out")
	f.waitIdle(sid)
	version := string(f.rows(sharePrivate)[homePlanVersion+"gate"])
	if version == "" || f.rows(limits)["home:gate"] != nil {
		t.Fatal("failed turn did not invalidate the plan")
	}
	limitsMust(t, f.srv.Update(f.ctx, func(tx state.Tx) error {
		return f.app.markAgentState(tx, "gate", apppb.AgentState_AGENT_STATE_SIGNED_OUT, "")
	}))
	if string(f.rows(sharePrivate)[homePlanVersion+"gate"]) != version {
		t.Fatal("repeated sign-out changed the plan version")
	}
	agent := &apppb.Agent{}
	if err := proto.Unmarshal(f.rows(agents)["gate"], agent); err != nil {
		t.Fatal(err)
	}
	if agent.GetState() != apppb.AgentState_AGENT_STATE_SIGNED_OUT || !strings.HasPrefix(f.lastTurn(sid), "TURN_STATUS_FAILED") {
		t.Fatalf("agent %v after %s", agent.GetState(), f.lastTurn(sid))
	}
}

func TestHomeOAuthDenialSignsOutOnTheFailedTurn(t *testing.T) {
	f := newFixture(t)
	create(f)
	f.must("session.send", send("home denial"))
	f.started("home denial")
	f.agent.release <- fmt.Errorf("%w: %w. Please run /login", ErrSignedOut, ErrOAuthRevoked)
	f.waitIdle(sid)

	// The gate has no account probe that could repair a missed sign-out.
	last := f.session(sid).GetLastTurn()
	if last.GetStatus() != apppb.TurnStatus_TURN_STATUS_FAILED || !strings.Contains(last.GetError(), "/login") {
		t.Error("the failed turn lost the sign-in instruction")
	}
	agent := &apppb.Agent{}
	if err := proto.Unmarshal(f.rows(agents)["gate"], agent); err != nil {
		t.Fatal(err)
	}
	if agent.GetState() != apppb.AgentState_AGENT_STATE_SIGNED_OUT {
		t.Error("home account was not signed out when the turn ended")
	}
}

// A turn through a provider reports the provider's account: the agent
// signed out of itself stays so, and drafts go on through a provider.
func TestAProvidersAccountLeavesTheAgentSignedOut(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a, _, cancel := accountApp(t, func(context.Context) (*apppb.AgentAccount, error) {
			return nil, ErrSignedOut
		})
		defer func() { cancel(); a.turns.Wait() }()
		synctest.Wait()
		ctx := context.Background()
		if err := a.srv.Update(ctx, func(tx state.Tx) error {
			return saveSession(tx, &apppb.Session{Id: "s", Agent: "gate", Provider: "p"})
		}); err != nil {
			t.Fatal(err)
		}
		out := &output{a: a, id: "s", t: &turn{ctx: ctx, ref: SessionRef{Provider: &Provider{ID: "p"}}}}
		if err := out.Account(&apppb.AgentAccount{Label: "Claude Max"}, nil); err != nil {
			t.Fatal(err)
		}
		a.probeAccounts(ctx)
		synctest.Wait()
		page := readAgentCommands(t, a, 0)
		agent := &apppb.Agent{}
		if err := proto.Unmarshal(page.Rows[0].Data, agent); err != nil {
			t.Fatal(err)
		}
		if agent.GetState() != apppb.AgentState_AGENT_STATE_SIGNED_OUT || agent.GetAccount() != nil {
			t.Fatalf("agent %v, account %v", agent.GetState(), agent.GetAccount())
		}
	})
}
