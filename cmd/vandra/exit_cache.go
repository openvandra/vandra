package main

import (
	"fmt"

	"github.com/openvandra/vandra/internal/apppb"
	"github.com/openvandra/vandra/internal/exit"
)

// cacheRewriteLine is the share of the prompt cache all grants' requests
// rewrote in the last hour and day, flagged where it is high.
func cacheRewriteLine(grants []*apppb.ExitGrant) string {
	hour, day := grantCacheTotals(grants)
	return fmt.Sprintf("cache rewrite\t1h %s · 24h %s", rewriteRate(hour), rewriteRate(day))
}

func grantCacheTotals(grants []*apppb.ExitGrant) (*apppb.CacheWindow, *apppb.CacheWindow) {
	hour, day := &apppb.CacheWindow{}, &apppb.CacheWindow{}
	for _, g := range grants {
		for _, sum := range []struct{ to, from *apppb.CacheWindow }{{hour, g.CacheHour}, {day, g.CacheDay}} {
			sum.to.Requests += sum.from.GetRequests()
			sum.to.CacheRead += sum.from.GetCacheRead()
			sum.to.CacheWrite += sum.from.GetCacheWrite()
		}
	}
	return hour, day
}

func rewriteRate(w *apppb.CacheWindow) string {
	rate, judged := exit.RewriteRate(w)
	switch {
	case w.Requests == 0:
		return "no requests"
	case !judged:
		return fmt.Sprintf("too little to judge (%d requests)", w.Requests)
	case rate > exit.HighRewriteRate:
		return fmt.Sprintf("%.1f%% HIGH (%d requests)", rate*100, w.Requests)
	}
	return fmt.Sprintf("%.1f%% (%d requests)", rate*100, w.Requests)
}
