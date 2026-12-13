package app

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
)

func TestCompactTokenLevelAndInstructions(t *testing.T) {
	f, g := newCompactFixture(t)
	const body = `{"session":"` + sid + `"}`
	for _, level := range []apppb.TokenLevel{apppb.TokenLevel_TOKEN_LEVEL_READ, apppb.TokenLevel_TOKEN_LEVEL_MESSAGE} {
		token, _ := f.newToken(level, networkScope(), time.Hour)
		if code, out := f.api(loopback, token, "session.compact", body); code != 403 || out["code"] != "forbidden" {
			t.Fatalf("%s: %d %v", level, code, out)
		}
	}
	token, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_CONTROL, networkScope(), time.Hour)
	if code, out := f.api(loopback, token, "session.compact", `{"session":"`+sid+`","instructions":"keep decisions"}`); code != 422 || out["code"] != "unsupported" || !strings.Contains(out["message"].(string), "Retry without instructions") {
		t.Fatalf("instructions: %d %v", code, out)
	}
	code, out := f.api(loopback, token, "session.compact", body)
	if _, position := out["position"]; code != 200 || out["state"] != "started" || position || out["joined"] == true {
		t.Fatalf("compact: %d %v", code, out)
	}
	f.started("compact")
	g.release <- nil
	f.waitIdle(sid)
}

type instructedGate struct{ *compactGate }

func (g instructedGate) CompactWithInstructions(ctx context.Context, s SessionRef, out Output, instructions string) error {
	g.started <- instructions
	return g.Compact(ctx, s, out)
}

func TestTokenCompactionWaitsForTurnAndEmitsOnce(t *testing.T) {
	f := newFixtureWith(t, func(g *gate) Agent { return instructedGate{&compactGate{gate: g}} })
	create(f)
	setCompactSession(f, func(s *apppb.Session) { s.Native = "native" })
	token, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_CONTROL, networkScope(), time.Hour)
	f.must("session.send", send("working"))
	f.started("working")
	for _, joined := range []bool{false, true} {
		code, out := f.api(loopback, token, "session.compact", `{"session":"`+f.app.sessionURI(sid)+`","instructions":"keep decisions"}`)
		if code != 200 || out["state"] != "queued" || out["position"] != float64(1) || (out["joined"] == true) != joined {
			t.Fatalf("queue: %d %v", code, out)
		}
	}
	if f.turn(1).GetEndedMs() != 0 || len(f.queue(sid)) != 1 {
		t.Fatal("compaction did not wait for the running turn")
	}
	writeUsage := func(at int64) {
		t.Helper()
		err := f.srv.Update(f.ctx, func(tx state.Tx) error {
			return putMessage(tx, usage, pastID("gate", "native"), &apppb.SessionUsage{Context: 300, Window: 1200, ContextMs: at, UpdatedMs: time.Now().UnixMilli()})
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	writeUsage(time.Now().UnixMilli())
	if s := listSessions(t, f.app, 1).GetSessions()[0]; s.GetContextTokens() != 300 || s.GetContextWindow() != 1200 || s.GetContextPercent() != 25 {
		t.Fatalf("context before: %v", s)
	}
	f.agent.release <- nil
	f.started("keep decisions")
	f.started("compact")
	if f.turn(1).GetEndedMs() == 0 {
		t.Fatal("compaction started before turn ended")
	}
	f.agent.release <- nil
	f.waitIdle(sid)
	events, _ := f.feed(nil)
	count := 0
	r := f.turn(2)
	for _, e := range events {
		if c := e.GetSessionCompacted(); c != nil {
			count++
			if c.GetTurn() != r.GetId() || c.GetReattached() || c.GetBeforeTokens() != 300 || c.GetDurationMs() != r.GetEndedMs()-r.GetStartedMs() {
				t.Fatalf("compact event: %v", c)
			}
		}
	}
	if count != 1 {
		t.Fatalf("got %d compact events", count)
	}
	writeUsage(r.GetEndedMs() - 1)
	if s := listSessions(t, f.app, 1).GetSessions()[0]; s.ContextTokens != nil || s.ContextWindow != nil || s.ContextPercent != nil {
		t.Fatalf("stale context: %v", s)
	}
	writeUsage(r.GetEndedMs() + 1)
	if s := listSessions(t, f.app, 1).GetSessions()[0]; s.GetContextTokens() != 300 {
		t.Fatalf("missing fresh context: %v", s)
	}
}

func TestRepeatedCompactWhileStartingAndRunning(t *testing.T) {
	f, g := newCompactFixture(t)
	token, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_CONTROL, networkScope(), time.Hour)
	compact := func() {
		t.Helper()
		code, out := f.api(loopback, token, "session.compact", `{"session":"`+sid+`","priority":"urgent"}`)
		if _, ok := out["position"]; code != 200 || out["state"] != "started" || ok || out["joined"] != true {
			t.Fatalf("response: %d %v", code, out)
		}
	}
	f.stop()
	f.must("session.compact", urgentCompact())
	f.must("session.compact", urgentCompact())
	if len(f.queue(sid)) != 0 {
		t.Fatal("second compaction queued during startup")
	}
	f.restart()
	f.started("compact")
	compact()
	g.release <- nil
	f.waitIdle(sid)
	if g.calls.Load() != 1 || f.session(sid).GetTurns() != 1 {
		t.Fatal("duplicate compaction")
	}
}
