package app

import (
	"fmt"
	"testing"
	"time"
	_ "time/tzdata"

	"github.com/openvandra/vandra/internal/apppb"
)

func TestDailyTimerAcrossClockChanges(t *testing.T) {
	for _, tc := range []struct {
		first, next time.Time
	}{
		// 09:00 in New York is 23 hours later in spring, 25 in autumn.
		{time.Date(2026, 3, 7, 14, 0, 0, 0, time.UTC), time.Date(2026, 3, 8, 13, 0, 0, 0, time.UTC)},
		{time.Date(2026, 10, 31, 13, 0, 0, 0, time.UTC), time.Date(2026, 11, 1, 14, 0, 0, 0, time.UTC)},
		// The clock skips 02:30 entirely on the intervening Sunday.
		{time.Date(2026, 3, 7, 7, 30, 0, 0, time.UTC), time.Date(2026, 3, 9, 6, 30, 0, 0, time.UTC)},
	} {
		timer := &apppb.WatchTimer{AtMs: tc.first.UnixMilli(), DailyZone: "America/New_York"}
		now := tc.first.Add(-time.Minute)
		q := &apppb.WatchSession{Name: "Review", Repeat: true, ExpiresS: uint32(tc.next.Sub(now).Seconds()), Source: &apppb.WatchSession_Timer{Timer: timer}}
		w, err := watchSpec(q, now)
		if err != nil {
			t.Fatal(err)
		}
		if got := w.nextTimer(tc.first); !got.Equal(tc.next) || w.MaxFires != 2 {
			t.Errorf("after %v got %v (%d fires), want %v (2 fires)", tc.first, got, w.MaxFires, tc.next)
		}
	}
}

func TestDailyTimerFiresOnceDuringRepeatedHour(t *testing.T) {
	first := time.Date(2026, 10, 31, 5, 30, 0, 0, time.UTC)
	timer := &apppb.WatchTimer{AtMs: first.UnixMilli(), DailyZone: "America/New_York"}
	q := &apppb.WatchSession{Name: "Review", Repeat: true, ExpiresS: 3 * 86400, Source: &apppb.WatchSession_Timer{Timer: timer}}
	w, err := watchSpec(q, first.Add(-time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	repeated := w.nextTimer(first)
	if (!repeated.Equal(first.Add(24*time.Hour)) && !repeated.Equal(first.Add(25*time.Hour))) ||
		!w.nextTimer(repeated).Equal(first.Add(49*time.Hour)) {
		t.Fatalf("expected one 01:30 wake per date: %v", w.Daily)
	}
}

func TestDailyTimerResumesWithoutReplayingMissedDays(t *testing.T) {
	f, _ := newMessagingFixture(t)
	first := time.Now().Add(time.Hour).Truncate(time.Millisecond)
	args := fmt.Sprintf(`{"name":"Review","repeat":true,"expires_s":604800,"max_fires":2,"timer":{"at_ms":%d,"daily_zone":"Asia/Singapore"}}`, first.UnixMilli())
	if _, err := f.app.watchTool(f.ctx, sidA, nil, []byte(args)); err != nil {
		t.Fatal(err)
	}
	f.stop()
	f.restart()
	f.send(sidA, "hold")
	if _, _, _, err := f.app.scanWatches(f.ctx, nil, first.Add(52*time.Hour)); err != nil {
		t.Fatal(err)
	}
	got := f.session(sidA).Watches
	next := first.Add(72 * time.Hour)
	if len(got) != 1 || got[0].NextMs != next.UnixMilli() || len(f.queue(sidA)) != 1 {
		t.Fatalf("lost daily cadence: %v", got)
	}
	if _, _, _, err := f.app.scanWatches(f.ctx, nil, next); err != nil {
		t.Fatal(err)
	}
	if len(f.session(sidA).Watches) != 0 || len(f.queue(sidA)) != 1 {
		t.Fatal("missed days produced extra wakes or bypassed max_fires")
	}
}

func TestDailyTimerRejectsInvalidSchedules(t *testing.T) {
	now := time.Now()
	for _, tc := range []struct {
		repeat bool
		zone   string
		every  uint32
	}{
		{true, "Local", 0}, {true, "Not/AZone", 0}, {true, "UTC", 86400}, {false, "UTC", 0},
	} {
		timer := &apppb.WatchTimer{AtMs: now.Add(time.Minute).UnixMilli(), DailyZone: tc.zone, EveryS: tc.every}
		q := &apppb.WatchSession{Name: "Review", Repeat: tc.repeat, Source: &apppb.WatchSession_Timer{Timer: timer}}
		if _, err := watchSpec(q, now); rejected(err) != "invalid" {
			t.Errorf("accepted invalid schedule: %+v", tc)
		}
	}
}
