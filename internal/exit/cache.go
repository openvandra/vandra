package exit

import (
	"errors"
	"math"
	"time"

	"github.com/openvandra/vandra/internal/apppb"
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
	hour := now.Unix() / 3600
	fraction := 1 - float64(now.Sub(now.Truncate(time.Hour)))/float64(time.Hour)
	rows, err := d.db.Query(`WITH weighted AS (
 SELECT *, CASE utc_hour WHEN ?1 THEN 1 WHEN ?1-1 THEN ?2 ELSE 0 END AS h,
 CASE utc_hour WHEN ?1-24 THEN ?2 ELSE 1 END AS d FROM hourly
 WHERE utc_hour BETWEEN ?1-24 AND ?1 AND grant_id!='')
 SELECT grant_id,total(requests*h),total(cache_read*h),total(cache_write*h),
 total(requests*d),total(cache_read*d),total(cache_write*d)
 FROM weighted GROUP BY grant_id LIMIT ?3`, hour, fraction, limit)
	if err != nil {
		return nil, err
	}
	out := map[string]grantCache{}
	for rows.Next() {
		var id string
		var hn, dn float64
		var hr, hw, dr, dw float64
		if err = rows.Scan(&id, &hn, &hr, &hw, &dn, &dr, &dw); err != nil {
			break
		}
		out[id] = grantCache{
			hour: weightedWindow(hn, hr, hw),
			day:  weightedWindow(dn, dr, dw),
		}
	}
	return out, errors.Join(err, rows.Err(), rows.Close())
}

func weightedWindow(requests, read, write float64) *apppb.CacheWindow {
	w := &apppb.CacheWindow{CacheRead: int64(read), CacheWrite: int64(write)}
	if requests > 0 || read > 0 || write > 0 {
		w.Requests = max(1, uint64(math.Round(requests)))
	}
	return w
}
