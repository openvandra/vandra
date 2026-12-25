package app

import (
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/apppb"
)

// A borrower's slots stay bounded however long it borrows, and drop what
// is over a day old.
func TestCacheSlotsBounded(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	var slots []*apppb.CacheSlot
	for i := range 3 * maxCacheSlots {
		slots = addCacheSlot(slots, start.Add(time.Duration(i)*cacheSlot), &apppb.BridgeUsage{CacheRead: 10, CacheWrite: 1})
	}
	slots = addCacheSlot(slots, start.Add(time.Duration(3*maxCacheSlots-1)*cacheSlot+time.Minute), &apppb.BridgeUsage{CacheRead: 10})
	if len(slots) != maxCacheSlots {
		t.Fatalf("%d slots, want %d", len(slots), maxCacheSlots)
	}
	last := slots[len(slots)-1]
	if last.Cache.Requests != 2 || last.Cache.CacheRead != 20 || last.Cache.CacheWrite != 1 {
		t.Fatalf("last slot = %v", last.Cache)
	}
	if age := time.UnixMilli(last.StartMs).Sub(time.UnixMilli(slots[0].StartMs)); age != 24*time.Hour {
		t.Fatalf("oldest slot %v before the newest", age)
	}
}
