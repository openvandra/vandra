package app

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func childTimer(first time.Time) json.RawMessage {
	return json.RawMessage(fmt.Sprintf(`{"name":"Report","repeat":true,"max_fires":2,"timer":{"new_session":true,"at_ms":%d,"every_s":60,"prompt":"Report status\nhold"}}`, first.UnixMilli()))
}

func TestTimerWatchStartsFreshChildrenWithConsent(t *testing.T) {
	f, c := newMessagingFixture(t)
	first := time.Now().Add(time.Hour).Truncate(time.Millisecond)
	args := childTimer(first)
	allowed := false
	parent := f.session(sidA)
	ask := func(_ context.Context, r *apppb.Request) (Answer, error) {
		p := r.GetPermission()
		if !p.GetNode() || p.GetInputTruncated() || !strings.Contains(p.GetInput(), parent.Cwd) ||
			!strings.Contains(p.GetInput(), "Report status") || !strings.Contains(p.GetInput(), `"max_fires":2`) ||
			!strings.Contains(p.GetInput(), `"permission":"ask"`) || !strings.Contains(p.GetInput(), `"every_s":60`) {
			t.Fatalf("missing schedule details: %v", p)
		}
		if !allowed {
			return Answer{Option: consentDeny}, nil
		}
		return Answer{Option: consentAllow}, nil
	}
	if _, err := f.app.watchTool(f.ctx, sidA, ask, args); rejected(err) != "declined" || len(f.session(sidA).Watches) != 0 {
		t.Fatalf("declined child timer: %v", err)
	}
	allowed = true
	if out, err := f.app.watchTool(f.ctx, sidA, ask, args); err != nil || !strings.Contains(out, "new child session") {
		t.Fatalf("register child timer: %s %v", out, err)
	}
	f.stop()
	f.restart()
	scan := func(n int) {
		t.Helper()
		if _, _, _, err := f.app.scanWatches(f.ctx, nil, first.Add(time.Duration(n)*time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	scan(0)
	watches := f.session(sidA).Watches
	if len(watches) != 1 || !watches[0].NewSession || watches[0].LastSessionId == "" {
		t.Fatalf("missing scheduled child: %v", watches)
	}
	firstID := watches[0].LastSessionId
	waitForWatch(t, f.ctx, func() bool { return findWatchWake(f, firstID, "Report status") })
	scan(1)
	if len(f.rows(sessions)) != 3 || len(f.session(sidA).Watches) != 1 {
		t.Fatal("overlapping runs consumed the schedule")
	}
	close(c.hold)
	f.waitIdle(firstID)
	scan(2)
	scan(3)
	for id := range f.rows(sessions) {
		if id == sidA || id == sidB {
			continue
		}
		f.waitIdle(id)
		s := f.session(id)
		if s.Parent != f.app.sessionURI(sidA) || s.Cwd != parent.Cwd || s.Permission != parent.Permission ||
			s.Depth != 1 || s.Turns != 1 || !findWatchWake(f, id, "Report status") {
			t.Fatalf("unexpected scheduled session: %v", s)
		}
	}
	if len(f.rows(sessions)) != 4 || len(f.session(sidA).Watches) != 0 || f.session(sidA).Turns != 0 {
		t.Fatal("expected exactly two fresh children and no parent wakes")
	}
}

func TestTimerWatchRechecksChildSettingsBeforeRegistration(t *testing.T) {
	f, _ := newMessagingFixture(t)
	args := childTimer(time.Now().Add(time.Hour))
	_, err := f.app.watchTool(f.ctx, sidA, func(context.Context, *apppb.Request) (Answer, error) {
		f.must("session.update", &apppb.UpdateSession{SessionId: sidA, Permission: proto.String("full"), PermissionRevision: proto.Int64(f.session(sidA).PermissionRevision)})
		return Answer{Option: consentAllow}, nil
	}, args)
	if rejected(err) != "invalid" || len(f.session(sidA).Watches) != 0 {
		t.Fatalf("accepted changed permission during consent: %v", err)
	}
}

func TestTimerWatchStopsBeforeStartingAChild(t *testing.T) {
	for _, change := range []string{"cancel", "expired", "permission", "no scheduled turns", "no agent turns"} {
		t.Run(change, func(t *testing.T) {
			f, _ := newMessagingFixture(t)
			first := time.Now().Add(time.Minute)
			timer := &apppb.WatchTimer{AtMs: first.UnixMilli(), EveryS: 60, Prompt: "Status", NewSession: true}
			f.must("session.watch", &apppb.WatchSession{SessionId: sidA, Name: "Report", Repeat: true, ExpiresS: 300, Source: &apppb.WatchSession_Timer{Timer: timer}})
			switch change {
			case "cancel":
				f.must("session.unwatch", &apppb.UnwatchSession{SessionId: sidA, Id: f.session(sidA).Watches[0].Id})
			case "expired":
				first = first.Add(time.Hour)
			case "permission":
				f.must("session.update", &apppb.UpdateSession{SessionId: sidA, Permission: proto.String("full"), PermissionRevision: proto.Int64(f.session(sidA).PermissionRevision)})
			case "no scheduled turns":
				f.restrict(apppb.AgentUse_AGENT_USE_AGENT)
			case "no agent turns":
				f.restrict(apppb.AgentUse_AGENT_USE_SCHEDULED)
			}
			if _, _, _, err := f.app.scanWatches(f.ctx, nil, first); err != nil {
				t.Fatal(err)
			}
			if len(f.rows(sessions)) != 2 || len(f.session(sidA).Watches) != 0 || f.session(sidA).Turns != 0 {
				t.Fatal("a stopped schedule left work behind")
			}
		})
	}
}

func TestTimerWatchChildBounds(t *testing.T) {
	f, _ := newMessagingFixture(t)
	first := time.Now().Add(time.Hour)
	timer := &apppb.WatchTimer{AtMs: first.UnixMilli(), NewSession: true, Prompt: "Status"}
	q := &apppb.WatchSession{SessionId: sidA, Name: "Report", Source: &apppb.WatchSession_Timer{Timer: timer}}
	f.reject("invalid", "session.watch", q)
	q.Repeat, timer.EveryS, timer.Prompt = true, 60, "  "
	f.reject("invalid", "session.watch", q)
	timer.Prompt = "Status"
	q.SessionId = sidB
	f.edit(sidB, func(s *apppb.Session) { s.Depth = 50 })
	f.must("session.update", &apppb.UpdateSession{SessionId: sidB, Permission: proto.String(dangerous), PermissionRevision: proto.Int64(f.session(sidB).PermissionRevision)})
	f.must("session.watch", q)
	if _, _, _, err := f.app.scanWatches(f.ctx, nil, first); err != nil {
		t.Fatal(err)
	}
	child := f.session(sidB).Watches[0].LastSessionId
	f.waitIdle(child)
	if f.session(child).Depth != 51 {
		t.Fatal("scheduled child lost its parent depth")
	}
	if f.session(child).Permission != "full" {
		t.Fatal("scheduled child did not cap Dangerous at the agent's own level")
	}
}

func TestScheduledChildWaitsForCapacity(t *testing.T) {
	f, c := newMessagingFixture(t, func(a *App) { a.SessionLimits.MaxActive = 1 })
	f.send(sidB, "hold")
	first := time.Now().Add(time.Minute)
	timer := &apppb.WatchTimer{AtMs: first.UnixMilli(), EveryS: 60, NewSession: true, Prompt: "Report"}
	f.must("session.watch", &apppb.WatchSession{SessionId: sidA, Name: "Report", Repeat: true, MaxFires: 1, Source: &apppb.WatchSession_Timer{Timer: timer}})
	if _, _, _, err := f.app.scanWatches(f.ctx, nil, first); err != nil {
		t.Fatal(err)
	}
	if len(f.rows(sessions)) != 2 || len(f.session(sidA).Watches) != 1 {
		t.Fatal("full Node lost a fire or exceeded its limit")
	}
	close(c.hold)
	f.waitIdle(sidB)
	if _, _, _, err := f.app.scanWatches(f.ctx, nil, first.Add(2*time.Second)); err != nil {
		t.Fatal(err)
	}
	if len(f.rows(sessions)) != 3 || len(f.session(sidA).Watches) != 0 {
		t.Fatal("timer did not resume after capacity returned")
	}
}

func TestScheduledChildRejectsRetargetedProvider(t *testing.T) {
	f, _ := newMessagingFixture(t)
	set := func(engine string) {
		if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
			s, err := loadSession(tx, sidA)
			if err != nil {
				return err
			}
			s.Provider = "bridge"
			if err := saveSession(tx, s); err != nil {
				return err
			}
			return tx.Put(providers, "bridge", mustMarshal(&apppb.Provider{Id: "bridge", Kind: apppb.ProviderKind_PROVIDER_KIND_BRIDGE, Engine: engine}))
		}); err != nil {
			t.Fatal(err)
		}
	}
	set("first")
	_, err := f.app.watchTool(f.ctx, sidA, func(context.Context, *apppb.Request) (Answer, error) {
		set("second")
		return Answer{Option: consentAllow}, nil
	}, childTimer(time.Now().Add(time.Hour)))
	if rejected(err) != "invalid" || len(f.session(sidA).Watches) != 0 {
		t.Fatalf("changed route accepted: %v", err)
	}
}

func TestScheduledChildKeepsPrivacyAndMemory(t *testing.T) {
	f := newFixture(t)
	f.app.offerAgent(f.ctx, Offered{ID: "claude", Name: "Claude", Agent: memoryGate{f.agent}}, "", false)
	f.must("session.create", &apppb.CreateSession{Id: sid, Agent: "claude", Cwd: t.TempDir(), ClaudeAutoMemory: proto.String("off"), ExitPrivacy: proto.String("sealed")})
	first := time.Now().Add(time.Minute)
	timer := &apppb.WatchTimer{AtMs: first.UnixMilli(), EveryS: 60, NewSession: true, Prompt: "Report"}
	f.must("session.watch", &apppb.WatchSession{SessionId: sid, Name: "Report", Repeat: true, Source: &apppb.WatchSession_Timer{Timer: timer}})
	if _, _, _, err := f.app.scanWatches(f.ctx, nil, first); err != nil {
		t.Fatal(err)
	}
	child := f.session(f.session(sid).Watches[0].LastSessionId)
	if child.ExitPrivacy != "sealed" || child.ClaudeAutoMemory != "off" {
		t.Fatalf("lost private settings: %v", child)
	}
}
