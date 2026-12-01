package browser

import (
	"context"
	"encoding/json"
	"os"
	"sort"
	"testing"
	"time"
)

type latencyPixel struct {
	white bool
	at    time.Time
}

// TestVideoLatency measures input through capture, encoding, CDP delivery,
// WebCodecs decode and canvas readback in a local Chromium loopback viewer.
// It deliberately excludes the Network and physical display scanout.
func TestVideoLatency(t *testing.T) {
	if os.Getenv("VANDRA_BROWSER_MEASURE") != "1" {
		t.Skip("opt-in measurement")
	}
	b := launched(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	p, err := b.NewPage(ctx, `data:text/html,<body style="margin:0;height:5000px;background:black"><input autofocus><script>
 let n=0;function mark(){document.body.style.background=++n%2?'white':'black'}
 for(const e of ['keydown','mousedown','wheel','mousemove'])addEventListener(e,mark);
 </script>`, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.SetViewport(ctx, Viewport{Width: 400, Height: 300, Scale: 1}); err != nil {
		t.Fatal(err)
	}
	if err := p.Stream(ctx, 400, 300, 1_000_000, StreamCodecs, func(Piece, error) {}); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = p.Unstream(ctx) }()
	_, session := b.capture.sessions()
	pixels := make(chan latencyPixel, 128)
	b.mu.Lock()
	original := b.handlers[session]
	b.handlers[session] = func(e Event) {
		original(e)
		if e.Method != "Runtime.bindingCalled" {
			return
		}
		var event struct{ Payload string }
		if json.Unmarshal(e.Params, &event) != nil {
			return
		}
		var message struct{ Pixel *bool }
		if json.Unmarshal([]byte(event.Payload), &message) == nil && message.Pixel != nil {
			select {
			case pixels <- latencyPixel{white: *message.Pixel, at: time.Now()}:
			default:
			}
		}
	}
	b.mu.Unlock()
	if err := b.evaluate(ctx, session, `(() => {
 const original=globalThis.vandraCapture;
 const canvas=new OffscreenCanvas(400,300),context=canvas.getContext('2d',{willReadFrequently:true});
 const decoder=new VideoDecoder({output(frame){context.drawImage(frame,0,0,400,300);frame.close();original(JSON.stringify({pixel:context.getImageData(350,200,1,1).data[0]>127}));},error(e){original(JSON.stringify({error:String(e)}));}});
 let configured=false;
 globalThis.vandraCapture=(payload)=>{
  original(payload);
  const p=JSON.parse(payload);
  if(!p.data)return;
  if(!configured){if(!p.key)return;decoder.configure({codec:p.codec,codedWidth:p.width,codedHeight:p.height,optimizeForLatency:true});configured=true;}
  decoder.decode(new EncodedVideoChunk({type:p.key?'key':'delta',timestamp:p.timestamp,data:Uint8Array.from(atob(p.data),c=>c.charCodeAt(0))}));
 };
 })()`, nil); err != nil {
		t.Fatal(err)
	}
	if err := p.StreamKey(ctx); err != nil {
		t.Fatal(err)
	}
	ready := time.Now()
	select {
	case <-pixels:
		t.Logf("loopback decoder startup %.1fms", float64(time.Since(ready).Microseconds())/1000)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	for _, kind := range []string{"typing", "clicking", "scrolling", "dragging"} {
		if action := os.Getenv("VANDRA_BROWSER_ACTION"); action != "" && action != kind {
			continue
		}
		// Wheel-handler paints can be held by Chromium's animated-content
		// capture sampler. Measure moved page pixels; the handler mode keeps
		// that separate paint path reproducible for capture diagnostics.
		contentScroll := kind == "scrolling" && os.Getenv("VANDRA_BROWSER_SCROLL_MARKER") != "handler"
		if contentScroll {
			if err := p.Evaluate(ctx, `document.querySelector('input')?.remove();document.body.insertAdjacentHTML('beforeend','<div id="bands" style="position:absolute;inset:0 0 auto;height:5000px;background:repeating-linear-gradient(black 0 10px,white 10px 20px)"></div>');scrollTo(0,0)`, nil); err != nil {
				t.Fatal(err)
			}
		}
		if kind == "dragging" {
			if err := p.Mouse(ctx, Mouse{Type: "mousePressed", X: 200, Y: 100, Button: "left", Buttons: 1, Clicks: 1}); err != nil {
				t.Fatal(err)
			}
		}
		var samples, acknowledgements []float64
		for i := 0; i < 50; i++ {
			time.Sleep(80 * time.Millisecond)
			for len(pixels) > 0 {
				<-pixels
			}
			var before int
			expression := "n"
			if contentScroll {
				expression = "Math.floor(scrollY/10)"
			}
			if err := p.Evaluate(ctx, expression, &before); err != nil {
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
			acknowledgements = append(acknowledgements, float64(time.Since(start).Microseconds())/1000)
			sampleTimeout := time.After(2 * time.Second)
			for {
				select {
				case <-sampleTimeout:
					t.Fatalf("%s sample %d: no matching pixel", kind, i)
				case pixel := <-pixels:
					if pixel.white == ((before+1)%2 == 1) {
						samples = append(samples, float64(pixel.at.Sub(start).Microseconds())/1000)
						goto measured
					}
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
			}
		measured:
			switch kind {
			case "typing":
				err = p.Key(ctx, Key{Type: "keyUp", Key: "a"})
			case "clicking":
				err = p.Mouse(ctx, Mouse{Type: "mouseReleased", X: 200, Y: 100, Button: "left", Clicks: 1})
			}
			if err != nil {
				t.Fatal(err)
			}
		}
		if kind == "dragging" {
			if err := p.Mouse(ctx, Mouse{Type: "mouseReleased", X: 249, Y: 100, Button: "left", Clicks: 1}); err != nil {
				t.Fatal(err)
			}
		}
		if contentScroll {
			if err := p.Evaluate(ctx, "document.getElementById('bands').remove()", nil); err != nil {
				t.Fatal(err)
			}
			t.Log("scroll marker: content displacement")
		}
		sort.Float64s(samples)
		sort.Float64s(acknowledgements)
		t.Logf("%s input-reply n=%d p50=%.1fms p95=%.1fms", kind, len(acknowledgements), acknowledgements[(len(acknowledgements)+1)/2-1], acknowledgements[(len(acknowledgements)*95+99)/100-1])
		t.Logf("%s input-to-video-canvas n=%d p50=%.1fms p95=%.1fms", kind, len(samples), samples[(len(samples)+1)/2-1], samples[(len(samples)*95+99)/100-1])
	}
	// Continuous animation reveals pacing independently of input round trips.
	for len(pixels) > 0 {
		<-pixels
	}
	if err := p.Evaluate(ctx, `window.animation=setInterval(mark,16)`, nil); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	timer := time.NewTimer(2 * time.Second)
	defer timer.Stop()
	frames := 0
	for {
		select {
		case <-pixels:
			frames++
		case <-timer.C:
			t.Logf("video canvas %.1f frames/s", float64(frames)/time.Since(start).Seconds())
			return
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
}
