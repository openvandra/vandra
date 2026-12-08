package exit

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/Bowl42/vandra/internal/apppb"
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
	now := time.Now()
	turn := func(grant string, ago time.Duration, read, write int64) {
		r := &turnRecord{started: now.Add(-ago), grant: grant, outcome: "completed", usage: &apppb.BridgeUsage{CacheRead: read, CacheWrite: write}}
		if err := db.insertTurn(r, now.Add(-ago), 1000); err != nil {
			t.Fatal(err)
		}
	}
	turn("busy", 30*time.Minute, 840_000, 160_000)
	turn("busy", 5*time.Hour, 9_000_000, 0)
	turn("busy", 25*time.Hour, 0, 9_000_000)
	turn("quiet", 10*time.Minute, 10_000, 5_000)
	got, err := db.cacheByGrant(now, 100)
	if err != nil {
		t.Fatal(err)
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
