package exit

import (
	"errors"
	"time"

	"github.com/Bowl42/vandra/internal/apppb"
)

// MinCacheTokens is the least prompt cache, read and written, a window
// needs before its rewrite rate is judged: below it a single new
// conversation would swing the rate.
const MinCacheTokens = 100_000

// HighRewriteRate is the rewrite rate above which a window is a warning:
// a healthy Exit rewrites about 4% of the cache it uses.
const HighRewriteRate = 0.10

// RewriteRate is the share of the prompt cache w used that its requests
// wrote rather than read; judged is false when w used too little to say.
func RewriteRate(w *apppb.CacheWindow) (rate float64, judged bool) {
	all := float64(w.GetCacheRead()) + float64(w.GetCacheWrite())
	if all <= 0 {
		return 0, false
	}
	return float64(w.GetCacheWrite()) / all, all >= MinCacheTokens
}

type grantCache struct{ hour, day *apppb.CacheWindow }

// cacheByGrant sums, by grant id, the cache of the requests that ended in
// the hour and the 24 hours before now; at most limit grants.
func (d *Database) cacheByGrant(now time.Time, limit int) (map[string]grantCache, error) {
	day, hour := now.Add(-24*time.Hour).UnixMilli(), now.Add(-time.Hour).UnixMilli()
	rows, err := d.db.Query(`SELECT grant_id,
 SUM(ended_ms >= ?1), TOTAL(CASE WHEN ended_ms >= ?1 THEN cache_read END), TOTAL(CASE WHEN ended_ms >= ?1 THEN cache_write END),
 COUNT(*), TOTAL(cache_read), TOTAL(cache_write)
 FROM turns WHERE ended_ms >= ?2 AND grant_id != '' GROUP BY grant_id LIMIT ?3`, hour, day, limit)
	if err != nil {
		return nil, err
	}
	out := map[string]grantCache{}
	for rows.Next() {
		var id string
		var hn, dn uint64
		var hr, hw, dr, dw float64
		if err = rows.Scan(&id, &hn, &hr, &hw, &dn, &dr, &dw); err != nil {
			break
		}
		out[id] = grantCache{
			hour: &apppb.CacheWindow{Requests: hn, CacheRead: int64(hr), CacheWrite: int64(hw)},
			day:  &apppb.CacheWindow{Requests: dn, CacheRead: int64(dr), CacheWrite: int64(dw)},
		}
	}
	return out, errors.Join(err, rows.Err(), rows.Close())
}
