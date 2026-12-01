package browser

import (
	"bytes"
	"context"
	"image/jpeg"
	"os"
	"sort"
	"testing"
	"time"
)

// Run with VANDRA_BROWSER_MEASURE=1 go test ./internal/app/browser -run TestInputLatency -v.
// This measures input to decoded JPEG pixels at the driver boundary, not
// display scanout or the Network transport. Each action changes a marker.
func TestInputLatency(t *testing.T) {
	if os.Getenv("VANDRA_BROWSER_MEASURE") != "1" {
		t.Skip("opt-in measurement")
	}
	b := launched(t)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	p, err := b.NewPage(ctx, `data:text/html,<body style="margin:0;height:5000px"><input autofocus><script>
 let n=0; function mark(){document.body.style.background=++n%2?'white':'black'}
 for(const e of ['keydown','mousedown','wheel','mousemove'])addEventListener(e,mark);
 </script>`, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.SetViewport(ctx, Viewport{Width: 400, Height: 300, Scale: 1}); err != nil {
		t.Fatal(err)
	}
	frames := make(chan Frame, 1)
	if err := p.Watch(ctx, 70, func(f Frame) {
		select {
		case frames <- f:
		default:
		}
	}); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = p.Unwatch(ctx) }()
	for _, kind := range []string{"typing", "clicking", "scrolling", "dragging"} {
		var samples []float64
		for i := 0; i < 12; i++ {
			// Settle and drain frames from the previous action.
			time.Sleep(60 * time.Millisecond)
			for len(frames) > 0 {
				<-frames
			}
			var before int
			if err := p.Evaluate(ctx, "n", &before); err != nil {
				t.Fatal(err)
			}
			start := time.Now()
			switch kind {
			case "typing":
				err = p.Key(ctx, Key{Type: "keyDown", Key: "a", Text: "a"})
			case "clicking":
				err = p.Mouse(ctx, Mouse{Type: "mousePressed", X: 200, Y: 100, Button: "left", Buttons: 1, Clicks: 1})
			case "scrolling":
				err = p.Mouse(ctx, Mouse{Type: "mouseWheel", X: 200, Y: 100, DeltaX: 1, DeltaY: 10})
			case "dragging":
				err = p.Mouse(ctx, Mouse{Type: "mouseMoved", X: float64(200 + i), Y: 100, Buttons: 1})
			}
			if err != nil {
				t.Fatal(err)
			}
			for {
				select {
				case f := <-frames:
					img, e := jpeg.Decode(bytes.NewReader(f.JPEG))
					if e != nil {
						t.Fatal(e)
					}
					r, _, _, _ := img.At(350, 200).RGBA()
					if (r > 32767) == ((before+1)%2 == 1) {
						samples = append(samples, float64(time.Since(start).Microseconds())/1000)
						goto measured
					}
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
			}
		measured:
		}
		sort.Float64s(samples)
		t.Logf("%s input-to-decoded-JPEG n=%d p50=%.1fms p95=%.1fms", kind, len(samples), samples[len(samples)/2], samples[len(samples)-1])
	}
}
