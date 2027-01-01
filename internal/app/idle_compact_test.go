package app

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/autocompact"
	"github.com/openvandra/vandra/internal/app/internal/plugin"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

type idleGate struct{ *compactGate }

func (*idleGate) SupportsIdleCompact() {}
func (g *idleGate) Turn(ctx context.Context, s SessionRef, p Prompt, out Output) error {
	if err := g.gate.Turn(ctx, s, p, out); err != nil {
		return err
	}
	if s.Native == "" && s.ForkFrom != "" {
		s.Native = "copy"
	}
	if p.Text == "at end" {
		return g.write(s, "boundary", "b", "auto")
	}
	if p.Text == "native" {
		// The prompt and response plus these items fill one read page.
		for i := range 254 {
			if err := g.write(s, "agent", turnID(int64(i)), "more"); err != nil {
				return err
			}
		}
		if err := g.write(s, "boundary", "b", "auto"); err != nil {
			return err
		}
	}
	return g.write(s, "usage", s.Turn, p.Text)
}

type idleMeter struct{ modelMeter }

func (*idleGate) MetersLinewise()                              {}
func (*idleGate) Meter() Meter                                 { return &idleMeter{} }
func (*idleGate) Ledger(context.Context) ([]LedgerFile, error) { return nil, nil }
func (*idleMeter) Line(b []byte) []Usage {
	f := strings.SplitN(string(b), "\t", 3)
	if len(f) != 3 {
		return nil
	}
	switch f[0] {
	case "boundary":
		return []Usage{{At: time.UnixMilli(1), Compacted: true, Boundary: &apppb.CompactBoundary{Trigger: "auto", BeforeTokens: proto.Int64(955000), AfterTokens: proto.Int64(25000)}}}
	case "usage":
		u := Usage{ID: f[1], At: time.Now(), Tokens: Tokens{Input: 100000, CacheRead: 90000, CacheWrite: 8000, CacheWriteHour: 1000, Output: 1000}}
		if f[2] == "low" {
			u.Tokens = Tokens{Input: 100}
		}
		return []Usage{u}
	}
	return nil
}

func (g *idleGate) Project(line []byte) ([]*apppb.Item, error) {
	if strings.HasPrefix(string(line), "boundary\t") || strings.HasPrefix(string(line), "usage\t") {
		return nil, nil
	}
	return g.compactGate.Project(line)
}

func idleFixture(t *testing.T) (*fixture, *idleGate) {
	t.Helper()
	var g *idleGate
	f := newFixtureWith(t, func(base *gate) Agent { g = &idleGate{&compactGate{gate: base}}; return g })
	loadedPlugins(t, f)
	create(f)
	setCompactSession(f, func(s *apppb.Session) { s.Native = "native" })
	return f, g
}

func TestIdleCompactUsesCurrentThresholdAfterQueueDrains(t *testing.T) {
	f, g := idleFixture(t)
	f.send(sid, "one")
	f.started("one")
	f.must("node.compactPolicy", &apppb.CompactPolicy{CompactThreshold: proto.Int32(200000)})
	f.must("node.compactPolicy", &apppb.CompactPolicy{Enabled: proto.Bool(false)})
	f.send(sid, "two")
	g.release <- nil
	f.started("two")
	g.release <- nil
	f.started("compact")
	f.must("session.compact", compactNow())
	f.must("session.compact", urgentCompact())
	f.send(sid, "three")
	g.release <- nil
	f.started("three")
	g.release <- nil
	f.waitIdle(sid)
	if g.calls.Load() != 1 {
		t.Fatal("repeated compaction")
	}
	token, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_READ, networkScope(), time.Hour)
	code, body := f.api(loopback, token, "session.compactPolicy", `{"session":"`+sid+`"}`)
	if code != 200 || body["enabled"] != false || !strings.Contains(pluginJSON(body), "node_threshold") || !strings.Contains(pluginJSON(body), "200000") {
		t.Fatalf("policy %d %v", code, body)
	}
}

func TestIdleCompactLatchSurvivesRestart(t *testing.T) {
	f, g := idleFixture(t)
	f.send(sid, "one")
	f.started("one")
	f.must("session.update", &apppb.UpdateSession{SessionId: sid, CompactThreshold: proto.Int32(180000)})
	g.release <- nil
	f.started("compact")
	f.send(sid, "queued during failure")
	g.release <- errors.New("compaction failed")
	f.started("queued during failure")
	g.release <- nil
	f.waitIdle(sid)
	f.stop()
	f.restart()
	loadedPlugins(t, f)
	for _, p := range []string{"high", "low"} {
		f.send(sid, p)
		f.started(p)
		g.release <- nil
		f.waitIdle(sid)
	}
	f.send(sid, "new crossing")
	f.started("new crossing")
	g.release <- nil
	f.started("compact")
	g.release <- nil
	f.waitIdle(sid)
	if g.calls.Load() != 2 {
		t.Fatal("failed to rearm")
	}
}

func TestNativeCompactAndPluginDisable(t *testing.T) {
	f, g := idleFixture(t)
	f.must("node.compactPolicy", &apppb.CompactPolicy{CompactThreshold: proto.Int32(150000)})
	f.send(sid, "native")
	f.started("native")
	g.release <- nil
	f.waitIdle(sid)
	token, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_READ, networkScope(), time.Hour)
	code, body := f.api(loopback, token, "session.compactPolicy", `{"session":"`+sid+`"}`)
	for _, want := range []string{"agent_native", "955000", "25000", "150000"} {
		if code != 200 || !strings.Contains(pluginJSON(body), want) {
			t.Fatalf("history %d %v", code, body)
		}
	}
	if _, _, err := loadedPlugins(t, f).grants.Disable(f.ctx, autocompact.ID, plugin.Caller{Device: &plugin.Device{Key: "c1", Member: true}}); err != nil {
		t.Fatal(err)
	}
	f.send(sid, "high")
	f.started("high")
	g.release <- nil
	f.waitIdle(sid)
	if g.calls.Load() != 0 {
		t.Fatal("unexpected idle compaction")
	}
}

func TestIdleCompactPolicyRejectsInvalidOverrides(t *testing.T) {
	f, _ := idleFixture(t)
	for _, n := range []int32{-2, 1000001} {
		if err := f.do("session.update", &apppb.UpdateSession{SessionId: sid, CompactThreshold: &n}); err == nil {
			t.Fatal("accepted invalid override")
		}
	}
	if _, err := f.app.updateTool(f.ctx, sid, nil, []byte(`{"compactThreshold":1}`)); err == nil {
		t.Fatal("agent changed threshold")
	}
	if f.session(sid).CompactThreshold != nil {
		t.Fatal("invalid setting persisted")
	}
}

func TestIdleCompactHistoryAndHighSummary(t *testing.T) {
	f, _ := idleFixture(t)
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		s, err := loadSession(tx, sid)
		if err != nil {
			return err
		}
		for n := int64(1); n <= 33; n++ {
			r := &apppb.Turn{Id: turnID(n), Compaction: true, TriggerSource: apppb.TriggerSource_TRIGGER_SOURCE_USER, CompactThreshold: proto.Int64(150000), Outcome: outcome(apppb.TurnStatus_TURN_STATUS_COMPLETED, "")}
			c := compactReading{records: []*apppb.CompactRecord{{BeforeTokens: proto.Int64(200000), AfterTokens: proto.Int64(151000)}}}
			compactRecords(s, r, c)
			if !s.CompactBlocked {
				t.Fatal("oversized summary rearmed compaction")
			}
			if err := saveCompactHistory(tx, s, r); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	token, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_READ, networkScope(), time.Hour)
	for _, tc := range []struct {
		page  string
		first string
	}{{"0", turnID(33)}, {"1", turnID(1)}} {
		code, body := f.api(loopback, token, "session.compactPolicy", `{"session":"`+sid+`","page":`+tc.page+`}`)
		if code != 200 || !strings.Contains(pluginJSON(body), tc.first) || !strings.Contains(pluginJSON(body), "151000") {
			t.Fatalf("page %s: %d %v", tc.page, code, body)
		}
	}
}

func TestAbandonedIdleCompactAdvancesWaitingMessage(t *testing.T) {
	f, g := idleFixture(t)
	f.stop()
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		s, err := loadSession(tx, sid)
		if err != nil {
			return err
		}
		s.State = apppb.SessionState_SESSION_STATE_RUNNING
		s.Turns = 1
		s.CompactBlocked = true
		r := &apppb.Turn{Id: turnID(1), StartedMs: time.Now().UnixMilli(), Compaction: true, TriggerSource: apppb.TriggerSource_TRIGGER_SOURCE_NODE_THRESHOLD, CompactThreshold: proto.Int64(100000)}
		if err := saveTurn(tx, sid, r); err != nil {
			return err
		}
		return saveSession(tx, s)
	}); err != nil {
		t.Fatal(err)
	}
	f.send(sid, "waiting")
	f.restart()
	f.started("waiting")
	g.release <- nil
	f.waitIdle(sid)
	if g.calls.Load() != 0 || len(f.queue(sid)) != 0 || f.session(sid).Turns != 2 {
		t.Fatal("lost message or repeated idle compaction")
	}
}

func TestIdleCompactReenabledAfterManualCompaction(t *testing.T) {
	f, g := idleFixture(t)
	f.must("node.compactPolicy", &apppb.CompactPolicy{CompactThreshold: proto.Int32(0)})
	f.must("session.compact", compactNow())
	f.started("compact")
	g.release <- nil
	f.waitIdle(sid)
	f.send(sid, "high")
	f.started("high")
	f.must("node.compactPolicy", &apppb.CompactPolicy{CompactThreshold: proto.Int32(190000)})
	g.release <- nil
	f.started("compact")
	g.release <- nil
	f.waitIdle(sid)
}

type idleCompactProcess struct {
	*idleGate
	managed chan bool
}

func (*idleCompactProcess) StopSession(context.Context, SessionRef) error { return nil }
func (g *idleCompactProcess) StartSession(_ context.Context, s SessionRef) error {
	g.managed <- s.IdleCompact
	return nil
}
func (*idleCompactProcess) Processes(context.Context) (map[string]Process, error) { return nil, nil }

func TestIdleCompactProcessStart(t *testing.T) {
	managed := make(chan bool, 1)
	f := newFixtureWith(t, func(base *gate) Agent { return &idleCompactProcess{&idleGate{&compactGate{gate: base}}, managed} })
	loadedPlugins(t, f)
	create(f)
	setCompactSession(f, func(s *apppb.Session) { s.Native = "native" })
	f.must("process.start", &apppb.StartSession{SessionId: sid})
	select {
	case ok := <-managed:
		if !ok {
			t.Fatal("process ignored idle policy")
		}
	case <-f.ctx.Done():
		t.Fatal("not started")
	}
}

func TestIdleCompactRespectsInterveningMessage(t *testing.T) {
	for _, tc := range []struct {
		priority        string
		promote, joined bool
	}{{"normal", true, false}, {"urgent", false, false}, {"urgent", true, true}} {
		f, g := idleFixture(t)
		f.must("node.compactPolicy", &apppb.CompactPolicy{Enabled: &tc.promote, CompactThreshold: proto.Int32(180000)})
		f.send(sid, "high")
		f.started("high")
		g.release <- nil
		f.started("compact")
		f.send(sid, "new context")
		f.must("session.compact", &apppb.CompactSession{SessionId: sid, Priority: tc.priority})
		g.release <- nil
		f.started("new context")
		g.release <- nil
		if !tc.joined {
			f.started("compact")
			g.release <- nil
		}
		f.waitIdle(sid)
		if (g.calls.Load() == 1) != tc.joined {
			t.Fatalf("priority %s, promotion %v, calls %d", tc.priority, tc.promote, g.calls.Load())
		}
	}
}

func TestIdleCompactFinalBoundaryStaysOnItsTurn(t *testing.T) {
	f, g := idleFixture(t)
	f.send(sid, "at end")
	f.started("at end")
	f.must("node.compactPolicy", &apppb.CompactPolicy{CompactThreshold: proto.Int32(170000)})
	g.release <- nil
	f.waitIdle(sid)
	f.send(sid, "low")
	f.started("low")
	g.release <- nil
	f.waitIdle(sid)
	before, after := f.turn(1), f.turn(2)
	if len(before.CompactRecords) != 1 || before.CompactRecords[0].GetThreshold() != 170000 || len(after.CompactRecords) != 0 {
		t.Fatalf("records %v, %v", before.CompactRecords, after.CompactRecords)
	}
}

func TestIdleCompactWindowAndFailedSummary(t *testing.T) {
	f, _ := idleFixture(t)
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		s := &apppb.Session{}
		r := &apppb.Turn{Compaction: true, Outcome: outcome(apppb.TurnStatus_TURN_STATUS_FAILED, "interrupted")}
		c := compactReading{window: 200000, records: []*apppb.CompactRecord{{AfterTokens: proto.Int64(50000)}}}
		if err := c.finishPolicy(tx, s, r); err != nil {
			return err
		}
		compactRecords(s, r, c)
		if r.GetCompactThreshold() != 140000 || !s.CompactBlocked || s.CompactWindow != 200000 {
			t.Fatal("did not cap threshold or suppress retry")
		}
		s.Model = "different"
		s.CompactWindow = 0
		if err := c.finishPolicy(tx, s, r); err != nil {
			return err
		}
		if s.CompactWindow != 0 {
			t.Fatal("carried over a stale window")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestIdleCompactIgnoresCopiedBoundaries(t *testing.T) {
	for _, mode := range []string{"fork", "rewind"} {
		t.Run(mode, func(t *testing.T) {
			f, g := idleFixture(t)
			if err := g.write(SessionRef{Native: "native"}, "boundary", "b", "auto"); err != nil {
				t.Fatal(err)
			}
			f.turned("low")
			id := sid
			if mode == "rewind" {
				f.must("session.rewind", &apppb.RewindSession{SessionId: sid, At: "r1"})
			} else {
				id = otherSid
				f.must("session.create", &apppb.CreateSession{Id: id, Copy: sid})
			}
			f.must("node.compactPolicy", &apppb.CompactPolicy{CompactThreshold: proto.Int32(190000)})
			f.send(id, "high")
			f.started("high")
			g.release <- nil
			f.started("compact")
			g.release <- nil
			f.waitIdle(id)
			if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
				history, err := recentCompactions(tx, id, 0)
				if err == nil && (len(history.Recent) != 1 || history.Recent[0].Source != "node_threshold") {
					t.Errorf("replayed copied boundaries: %v", history)
				}
				return err
			}); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestCompactLineUsesSelectedProviderAtLaunch(t *testing.T) {
	f, g := idleFixture(t)
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		s := &apppb.Session{CompactWindow: 1000000}
		for _, tc := range []struct{ window, want int64 }{{200000, 140000}, {1000000, 300000}} {
			tr := &turn{agent: g, record: &apppb.Turn{}, ref: SessionRef{Provider: &Provider{ContextWindow: tc.window}}}
			if err := f.app.prepareCompaction(tx, s, tr, &apppb.QueuedMessage{}, true); err != nil {
				return err
			}
			if got := tr.record.GetCompactThreshold(); got != tc.want {
				t.Errorf("window %d: launch threshold %d, want %d", tc.window, got, tc.want)
			}
			s.CompactWindow = tc.window
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

type compactModelGate struct{ *idleGate }

func (g compactModelGate) ContextWindows(_ context.Context, entries []*apppb.PluginContextWindow) ([]int64, error) {
	switch entries[0].Model {
	case "small":
		return []int64{200000}, nil
	case "large":
		return []int64{1000000}, nil
	case "unavailable":
		return nil, errors.New("resolver offline")
	}
	return nil, nil
}

func TestCompactLineLaunchMatrix(t *testing.T) {
	f, g := idleFixture(t)
	agent := compactModelGate{g}
	for _, account := range []string{"own", "borrowed", "bridge"} {
		for _, model := range []string{"large", "small", "unknown"} {
			for _, mode := range []string{"managed", "disabled", "session-off"} {
				for _, preference := range []string{"default", "custom"} {
					t.Run(strings.Join([]string{account, model, mode, preference}, "/"), func(t *testing.T) {
						s := &apppb.Session{Model: model}
						want := int64(300000)
						if preference == "custom" {
							s.CompactThreshold = proto.Int32(110000)
							want = 110000
						} else if model == "small" {
							want = 140000
						}
						if mode == "session-off" {
							s.CompactThreshold = proto.Int32(0)
						}
						if mode != "managed" {
							want = 0
						}
						tr := &turn{agent: agent, record: &apppb.Turn{}, ref: SessionRef{Model: model}}
						if account != "own" {
							s.Provider = account
							window := map[string]int64{"large": 1000000, "small": 200000}[model]
							tr.ref.Provider = &Provider{ID: account, ContextWindow: window, Bridged: account == "bridge"}
						}
						if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
							return f.app.prepareCompaction(tx, s, tr, &apppb.QueuedMessage{}, mode != "disabled")
						}); err != nil {
							t.Fatal(err)
						}
						if s.CompactWindow == 0 {
							resolveCompactLaunch(f.ctx, agent, &tr.ref)
						}
						if tr.ref.IdleCompact != (mode != "disabled") || tr.ref.IdleCompactThreshold != want {
							t.Fatalf("managed %t, threshold %d, want %d", tr.ref.IdleCompact, tr.ref.IdleCompactThreshold, want)
						}
					})
				}
			}
		}
	}
}

func TestCompactLineModelChange(t *testing.T) {
	f := newModeledFixture(t)
	create(f)
	s := f.session(sid)
	for _, tc := range []struct {
		model string
		want  int64
	}{{"small", 140000}, {"large", 300000}, {"unavailable", 300000}} {
		s.CompactWindow = 128000
		if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
			return f.app.chooseModel(tx, s, "", tc.model, "")
		}); err != nil {
			t.Fatal(err)
		}
		if s.CompactWindow != 0 {
			t.Fatal("retained the previous model window")
		}
		r := ref(s)
		compactLaunch(s, &r, autocompact.Target{Tokens: autocompact.Default, UseDefault: true}, true)
		resolveCompactLaunch(f.ctx, compactModelGate{}, &r)
		if r.IdleCompactThreshold != tc.want {
			t.Fatalf("%s: got %d, want %d", tc.model, r.IdleCompactThreshold, tc.want)
		}
	}
}

func TestCompactLineNativeCrossingAfterRestart(t *testing.T) {
	f, g := idleFixture(t)
	f.must("node.compactPolicy", &apppb.CompactPolicy{CompactThreshold: proto.Int32(20000)})
	f.send(sid, "native")
	f.started("native")
	g.release <- nil
	f.waitIdle(sid)
	if !f.session(sid).CompactBlocked || g.calls.Load() != 0 {
		t.Fatal("expected a single native attempt and a blocked high summary")
	}
	f.stop()
	f.restart()
	loadedPlugins(t, f)
	f.send(sid, "high")
	f.started("high")
	g.release <- nil
	f.waitIdle(sid)
	if g.calls.Load() != 0 {
		t.Fatal("repeated the same crossing after restart")
	}
}
