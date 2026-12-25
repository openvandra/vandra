package app

import (
	"time"

	"github.com/openvandra/vandra/internal/apppb"
)

const (
	cacheSlot = 10 * time.Minute
	// maxCacheSlots covers 24 hours and the slot now is in.
	maxCacheSlots = int(24*time.Hour/cacheSlot) + 1
)

// addCacheSlot counts a request's cache in the slot of now, dropping
// those over 24 hours old: slots stay oldest first and at most
// maxCacheSlots.
func addCacheSlot(slots []*apppb.CacheSlot, now time.Time, u *apppb.BridgeUsage) []*apppb.CacheSlot {
	start := now.Truncate(cacheSlot).UnixMilli()
	oldest := start - int64(maxCacheSlots-1)*cacheSlot.Milliseconds()
	kept := slots[:0]
	for _, s := range slots {
		if s.StartMs >= oldest && s.StartMs <= start {
			kept = append(kept, s)
		}
	}
	if n := len(kept); n == 0 || kept[n-1].StartMs != start {
		kept = append(kept, &apppb.CacheSlot{StartMs: start, Cache: &apppb.CacheWindow{}})
	}
	last := kept[len(kept)-1].Cache
	last.Requests++
	last.CacheRead = saturatedTokens(last.CacheRead, u.CacheRead)
	last.CacheWrite = saturatedTokens(last.CacheWrite, u.CacheWrite)
	return kept
}
