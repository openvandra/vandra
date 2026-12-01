package app

import (
	"fmt"
	"testing"
	"time"

	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

// BenchmarkBrowserBackpressure simulates 60fps capture and a transport
// taking 33ms per piece. Report cursor delay separately from throughput.
func BenchmarkBrowserBackpressure(b *testing.B) {
	for range b.N {
		v := newViewer()
		var held []*apppb.BrowserScreen
		var maxCursor, maxFrame time.Duration
		sent := 0
		requestKey := false
		for tick := 0; tick < 240; tick++ {
			now := time.Duration(tick) * time.Second / 60
			key := tick%120 == 0 || requestKey
			requestKey = v.piece(&apppb.BrowserScreen{Kind: &apppb.BrowserScreen_Video{Video: &apppb.BrowserVideo{Key: key, Timestamp: int64(now)}}}, key)
			if tick%7 == 3 {
				v.put("cursor", &apppb.BrowserScreen{Kind: &apppb.BrowserScreen_Cursor{Cursor: fmt.Sprint(int64(now))}})
			}
			if tick%2 != 0 {
				continue
			}
			if len(held) == 0 {
				held = v.take()
			}
			if len(held) > 0 {
				s := held[0]
				held = held[1:]
				if s.GetVideo() != nil {
					sent++
					maxFrame = max(maxFrame, now-time.Duration(s.GetVideo().GetTimestamp()))
				}
				if s.GetCursor() != "" {
					var at int64
					_, _ = fmt.Sscan(s.GetCursor(), &at)
					maxCursor = max(maxCursor, now-time.Duration(at))
				}
			}
		}
		b.ReportMetric(float64(maxCursor.Milliseconds()), "cursor-max-ms")
		b.ReportMetric(float64(maxFrame.Milliseconds()), "frame-max-ms")
		b.ReportMetric(float64(sent)/4, "frames/s")
	}
}
