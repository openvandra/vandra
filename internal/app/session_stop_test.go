package app

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// stopGate is a gate that keeps a process per session: it tells calls of
// each stop and start, with the session's native id, and whether a turn
// ran meanwhile.
type stopGate struct {
	*gate
	calls   chan string
	turning *atomic.Int32
}

func (g stopGate) Turn(ctx context.Context, s SessionRef, p Prompt, out Output) error {
	g.turning.Add(1)
	defer g.turning.Add(-1)
	return g.gate.Turn(ctx, s, p, out)
}

func (g stopGate) StopSession(_ context.Context, s SessionRef) error {
	g.calls <- "stop:" + s.Native + g.during()
	return nil
}

func (g stopGate) StartSession(_ context.Context, s SessionRef) error {
	tools := ""
	if len(s.Tools) > 0 {
		tools = "+tools"
	}
	if s.Provider != nil {
		tools += " on " + s.Provider.ID + "/" + s.Model
	}
	g.calls <- "start:" + s.Native + tools + g.during()
	return nil
}

func (g stopGate) during() string {
	if g.turning.Load() > 0 {
		return " during a turn"
	}
	return ""
}

func (g stopGate) Processes(context.Context) (map[string]Process, error) { return nil, nil }

func stopFixture(t *testing.T) (*fixture, chan string) {
	calls := make(chan string, 4)
	f := newFixtureWith(t, func(g *gate) Agent {
		g.bind = true
		return stopGate{gate: g, calls: calls, turning: new(atomic.Int32)}
	})
	return f, calls
}

func (f *fixture) called(calls <-chan string, want string) {
	f.t.Helper()
	select {
	case got := <-calls:
		if got != want {
			f.t.Fatalf("agent was asked %q, want %q", got, want)
		}
	case <-f.ctx.Done():
		f.t.Fatalf("agent never asked %q", want)
	}
}

// Stop cancels the turn in flight and ends the process only once the turn
// has; start resumes the conversation the session is bound to, with what
// a turn gives the process.
func TestStopEndsTheTurnThenTheProcessAndStartResumes(t *testing.T) {
	f, calls := stopFixture(t)
	create(f)
	f.must("session.send", send("hello"))
	f.started("hello")
	f.reject("running", "process.start", &apppb.StartSession{SessionId: sid})
	f.must("process.stop", &apppb.StopSession{SessionId: sid})
	f.called(calls, "stop:n1")
	f.waitIdle(sid)
	if got := f.lastTurn(sid); got != "TURN_STATUS_CANCELLED" {
		t.Fatalf("last turn %s", got)
	}
	f.must("process.start", &apppb.StartSession{SessionId: sid})
	f.called(calls, "start:n1+tools")
	f.must("session.send", send("next"))
	f.started("next")
}

// stopFails is a stopGate that cannot tell its process has ended.
type stopFails struct{ stopGate }

func (g stopFails) StopSession(ctx context.Context, s SessionRef) error {
	_ = g.stopGate.StopSession(ctx, s)
	return errors.New("process 7 is still running")
}

// The session says so, and takes messages again.
func TestAStopThatMayHaveFailedIsShownAndFreesTheSession(t *testing.T) {
	calls := make(chan string, 4)
	f := newFixtureWith(t, func(g *gate) Agent {
		g.bind = true
		return stopFails{stopGate{gate: g, calls: calls, turning: new(atomic.Int32)}}
	})
	create(f)
	f.must("process.stop", &apppb.StopSession{SessionId: sid})
	f.called(calls, "stop:")
	for f.lastTurn(sid) != "TURN_STATUS_FAILEDprocess 7 is still running" {
		if f.ctx.Err() != nil {
			t.Fatalf("last turn %q", f.lastTurn(sid))
		}
		time.Sleep(time.Millisecond)
	}
	f.must("session.send", send("hello"))
	f.started("hello")
}

func TestStartNeedsAConversationAndStopsAnAgentThatKeepsProcesses(t *testing.T) {
	f, _ := stopFixture(t)
	create(f)
	f.reject("invalid", "process.start", &apppb.StartSession{SessionId: sid})

	plain := newFixture(t)
	create(plain)
	plain.reject("unavailable", "process.stop", &apppb.StopSession{SessionId: sid})
	plain.reject("unavailable", "process.start", &apppb.StartSession{SessionId: sid})
}

// stopCarry is a stopGate whose turns outlive losing track of them.
type stopCarry struct {
	stopGate
	c *carryOn
}

func (g stopCarry) Reattach(ctx context.Context, s SessionRef, out Output) error {
	return g.c.Reattach(ctx, s, out)
}

// A stop asked while the Node has lost track of a turn, before it follows
// the turn again, still stops the process once that turn has ended.
func TestAStopOutlastsFollowingTheTurnAgain(t *testing.T) {
	calls := make(chan string, 4)
	f := newFixtureWith(t, func(g *gate) Agent {
		g.bind = true
		return stopCarry{stopGate{gate: g, calls: calls, turning: new(atomic.Int32)}, &carryOn{gate: g}}
	})
	create(f)
	f.must("session.send", send("hello"))
	f.started("hello")
	f.agent.release <- fmt.Errorf("lost the holder: %w", ErrLostTrack)
	for f.ctx.Err() == nil {
		f.app.mu.Lock()
		_, followed := f.app.active[sid]
		f.app.mu.Unlock()
		if !followed {
			break
		}
		time.Sleep(time.Millisecond)
	}
	f.must("process.stop", &apppb.StopSession{SessionId: sid})
	f.started("reattached")
	f.called(calls, "stop:n1")
	f.waitIdle(sid)
	if got := f.lastTurn(sid); got != "TURN_STATUS_CANCELLED" {
		t.Fatalf("last turn %s", got)
	}
}

// stopProvided is a stopGate that can run through a provider's endpoint.
type stopProvided struct{ stopGate }

func (g stopProvided) Models(ctx context.Context) ([]*apppb.Model, error) {
	return modeledGate{g.gate}.Models(ctx)
}
func (stopProvided) ProviderDialects() []string { return []string{dResponses} }
func (stopProvided) ClaudeAccount() bool        { return false }

// Started with its agent's own configuration off, a session runs through
// the provider standing in, as its next turn would.
func TestStartUsesTheProviderStandingInForAnOwnConfigurationOff(t *testing.T) {
	calls := make(chan string, 4)
	secrets := filepath.Join(t.TempDir(), "secrets")
	f := waitModels(t, newFixtureWith(t, func(g *gate) Agent {
		g.bind = true
		return stopProvided{stopGate{gate: g, calls: calls, turning: new(atomic.Int32)}}
	}, func(a *App) { a.Secrets = secrets }))
	create(f)
	f.must("session.send", send("hello"))
	f.started("hello")
	f.agent.release <- nil
	f.waitIdle(sid)
	f.must("provider.save", endpoint("relay-model"))
	f.must("session.update", &apppb.UpdateSession{SessionId: sid, Provider: proto.String(pid), Model: proto.String("relay-model"), Effort: proto.String("")})
	f.must("session.update", &apppb.UpdateSession{SessionId: sid, Provider: proto.String(""), Model: proto.String(""), Effort: proto.String("")})
	f.must("agent.setOwn", &apppb.SetAgentOwn{Agent: "gate", Off: proto.Bool(true)})
	f.must("process.start", &apppb.StartSession{SessionId: sid})
	f.called(calls, "start:n1+tools on "+pid+"/relay-model")
	if s := f.session(sid); s.GetProvider() != pid {
		t.Fatalf("the stand-in was not chosen for the session: %q", s.GetProvider())
	}
}

// A start its next turn would be refused is refused as it is asked, saying
// why, and starts nothing.
func TestStartIsRefusedAsItsNextTurnWouldBe(t *testing.T) {
	calls := make(chan string, 4)
	f := waitModels(t, newFixtureWith(t, func(g *gate) Agent {
		g.bind = true
		return stopProvided{stopGate{gate: g, calls: calls, turning: new(atomic.Int32)}}
	}))
	create(f)
	f.must("session.send", send("hello"))
	f.started("hello")
	f.agent.release <- nil
	f.waitIdle(sid)
	f.must("agent.setOwn", &apppb.SetAgentOwn{Agent: "gate", Off: proto.Bool(true)})
	var r *state.Rejection
	if err := f.do("process.start", &apppb.StartSession{SessionId: sid}); !errors.As(err, &r) || r.Code != "unavailable" || !strings.Contains(r.Message, "is off") {
		t.Fatalf("start: %v", err)
	}
	if f.app.stopAsked(sid) {
		t.Fatal("a refused start was kept")
	}
}
