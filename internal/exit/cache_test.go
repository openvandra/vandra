package exit

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/apppb"
)

// A grant whose Exit replaces its runs rewrites its whole context: its
// last hour is flagged while its older, healthy traffic is not, and a
// grant with too little traffic is not judged at all.
func TestCacheRewriteWindows(t *testing.T) {
	db, err := OpenDatabase(filepath.Join(t.TempDir(), "exit.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	now := time.Now().Truncate(time.Hour).Add(35 * time.Minute)
	turn := func(grant string, ago time.Duration, read, write int64) {
		r := &turnRecord{grant: grant, outcome: "completed", usage: &apppb.BridgeUsage{CacheRead: read, CacheWrite: write}}
		if err := db.insertTurn(r, now.Add(-ago)); err != nil {
			t.Fatal(err)
		}
	}
	turn("busy", 25*time.Hour, 0, 9_000_000)
	turn("busy", 5*time.Hour, 9_000_000, 0)
	turn("idle", 5*time.Hour, 100, 0)
	turn("busy", 30*time.Minute, 840_000, 160_000)
	turn("quiet", 10*time.Minute, 10_000, 5_000)
	got, err := db.cacheByGrant(now, 100)
	if err != nil {
		t.Fatal(err)
	}
	if idle := got["idle"]; idle.hour.Requests != 0 || idle.day.Requests != 1 {
		t.Fatalf("idle windows = %v / %v", idle.hour, idle.day)
	}
	busy := got["busy"]
	if busy.hour.Requests != 1 || busy.day.Requests != 2 || busy.day.CacheRead != 9_840_000 || busy.day.CacheWrite != 160_000 {
		t.Fatalf("busy windows = %v / %v", busy.hour, busy.day)
	}
	if rate, judged := RewriteRate(busy.hour); !judged || rate <= HighRewriteRate {
		t.Fatalf("last hour %.3f judged %v, want flagged", rate, judged)
	}
	if rate, judged := RewriteRate(busy.day); !judged || rate > HighRewriteRate {
		t.Fatalf("last day %.3f judged %v, want healthy", rate, judged)
	}
	if rate, judged := RewriteRate(got["quiet"].hour); judged {
		t.Fatalf("15k cache tokens judged at %.3f", rate)
	}
}

func TestHourlyOverlap(t *testing.T) {
	db, err := OpenDatabase(filepath.Join(t.TempDir(), "exit.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	at := time.Date(2026, 3, 2, 0, 0, 0, 0, time.UTC)
	for _, age := range []int{24, 1, 0} {
		if err = db.insertTurn(&turnRecord{grant: "g", usage: &apppb.BridgeUsage{CacheRead: 3600}}, at.Add(-time.Duration(age)*time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		offset    time.Duration
		hour, day int64
	}{
		{-time.Second, 3600, 7200}, {0, 7200, 10800}, {30 * time.Minute, 5400, 9000}, {time.Hour - time.Second, 3601, 7201}, {2*time.Hour - time.Second, 1, 7200},
	} {
		got, err := db.cacheByGrant(at.Add(c.offset), 1)
		g := got["g"]
		if err != nil || g.hour.GetRequests() < 1 || g.hour.GetCacheRead() != c.hour || g.day.GetCacheRead() != c.day {
			t.Errorf("offset %v: %v %v %v", c.offset, g.hour, g.day, err)
		}
	}
}
