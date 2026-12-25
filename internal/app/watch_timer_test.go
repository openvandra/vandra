package app

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/apppb"
)

func TestRepeatingTimerResumesOnItsOriginalSchedule(t *testing.T) {
	f, _ := newMessagingFixture(t)
	first := time.Now().Add(time.Hour).Truncate(time.Millisecond)
	args := json.RawMessage(fmt.Sprintf(`{"name":"Review","repeat":true,"max_fires":2,"timer":{"at_ms":%d,"every_s":60,"prompt":"Check the preview"}}`, first.UnixMilli()))
	if _, err := f.app.watchTool(f.ctx, sidA, nil, args); err != nil {
		t.Fatal(err)
	}
	f.stop()
	f.restart()
	f.send(sidA, "hold")
	scan := func(at time.Time) {
		t.Helper()
		jobs, _, _, err := f.app.scanWatches(f.ctx, nil, at)
		if err != nil || len(jobs) > 0 {
			t.Fatalf("timer ran a command or failed: %v, %v", jobs, err)
		}
	}
	scan(first.Add(2*time.Minute + 3*time.Second))
	got := f.session(sidA).Watches
	if len(got) != 1 || got[0].NextMs != first.Add(3*time.Minute).UnixMilli() {
		t.Fatalf("lost schedule: %v", got)
	}
	scan(first.Add(3*time.Minute - time.Millisecond))
	if q := f.queue(sidA); len(q) != 1 || !strings.Contains(q[0].Text, `fire="1" of="2"`) ||
		!strings.Contains(q[0].Text, "Check the preview") || q[0].GetWatch().GetOutput() != "Check the preview" ||
		!strings.Contains(q[0].Text, "scheduled reminder") {
		t.Fatalf("unexpected reminder: %v", q)
	}
	scan(first.Add(3 * time.Minute))
	scan(first.Add(4 * time.Minute))
	if q := f.queue(sidA); len(q) != 1 || !strings.Contains(q[0].Text, `fire="2" of="2"`) ||
		!strings.Contains(q[0].Text, "This watch has ended.") || len(f.session(sidA).Watches) != 0 ||
		useOf(q[0]) != apppb.AgentUse_AGENT_USE_SCHEDULED {
		t.Fatalf("expected only the final scheduled wake: %v", q)
	}
}

func TestRepeatingTimerCancellationAndExpiry(t *testing.T) {
	for _, cancel := range []bool{false, true} {
		t.Run(fmt.Sprintf("cancel=%t", cancel), func(t *testing.T) {
			f, _ := newMessagingFixture(t)
			f.send(sidA, "hold")
			first := time.Now().Add(time.Minute)
			timer := &apppb.WatchTimer{AtMs: first.UnixMilli(), EveryS: 60, Prompt: "Review task"}
			f.must("session.watch", &apppb.WatchSession{SessionId: sidA, Name: "Review", Repeat: true, ExpiresS: 300, Source: &apppb.WatchSession_Timer{Timer: timer}})
			if _, _, _, err := f.app.scanWatches(f.ctx, nil, first); err != nil {
				t.Fatal(err)
			}
			if cancel {
				f.must("session.unwatch", &apppb.UnwatchSession{SessionId: sidA, Id: f.session(sidA).Watches[0].Id})
			}
			if _, _, _, err := f.app.scanWatches(f.ctx, nil, first.Add(time.Hour)); err != nil {
				t.Fatal(err)
			}
			q := f.queue(sidA)
			if len(f.session(sidA).Watches) != 0 {
				t.Fatal("timer stayed active")
			}
			if cancel {
				if len(q) != 0 {
					t.Fatalf("cancelled wake stayed queued: %v", q)
				}
			} else if len(q) != 1 || q[0].GetWatch().GetReason() != "expired" || strings.Contains(q[0].Text, "Review task") {
				t.Fatalf("stale reminder after expiry: %v", q)
			}
		})
	}
}

func TestOneShotTimerDropsExpiredPrompt(t *testing.T) {
	f, _ := newMessagingFixture(t)
	f.send(sidA, "hold")
	first := time.Now().Add(time.Minute)
	timer := &apppb.WatchTimer{AtMs: first.UnixMilli(), Prompt: "Check deployment"}
	f.must("session.watch", &apppb.WatchSession{SessionId: sidA, Name: "Review", ExpiresS: 120, Source: &apppb.WatchSession_Timer{Timer: timer}})
	if _, _, _, err := f.app.scanWatches(f.ctx, nil, first.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	q := f.queue(sidA)
	if len(q) != 1 || q[0].GetWatch().GetReason() != "expired" ||
		q[0].GetWatch().GetOutput() != "" || strings.Contains(q[0].Text, timer.Prompt) {
		t.Fatalf("stale one-shot reminder: %v", q)
	}
}

func TestTimerWatchRejectsInvalidSchedules(t *testing.T) {
	now := time.Now()
	for _, tc := range []struct {
		repeat       bool
		every, fires uint32
		prompt       string
	}{
		{true, 0, 0, ""}, {false, 60, 0, ""}, {true, 14, 0, ""}, {true, 86401, 0, ""}, {true, 60, 21, ""},
		{true, 60, 2, "bad\x00prompt"}, {false, 0, 0, strings.Repeat("a", 4097)},
	} {
		timer := &apppb.WatchTimer{AtMs: now.Add(time.Minute).UnixMilli(), EveryS: tc.every, Prompt: tc.prompt}
		q := &apppb.WatchSession{Name: "Review", Repeat: tc.repeat, MaxFires: tc.fires, Source: &apppb.WatchSession_Timer{Timer: timer}}
		if _, err := watchSpec(q, now); rejected(err) != "invalid" {
			t.Errorf("accepted invalid timer: repeat=%t every=%d fires=%d prompt length=%d", tc.repeat, tc.every, tc.fires, len(tc.prompt))
		}
	}
}
