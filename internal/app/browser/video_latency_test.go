package browser

import (
	"context"
	"encoding/json"
	"fmt"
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
	if _, err := p.Stream(ctx, 400, 300, streamFPS, 1_000_000, StreamCodecs, func(Piece, error) {}); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = p.Unstream(ctx) }()
	pixels := videoViewer(t, ctx, b, p, 350, 200)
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

// videoViewer decodes the page's stream in a loopback viewer on the
// capture page and reports whether the pixel at x, y is white.
func videoViewer(t *testing.T, ctx context.Context, b *Browser, p *Page, x, y int) <-chan latencyPixel {
	t.Helper()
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
	if err := b.evaluate(ctx, session, fmt.Sprintf(`(() => {
 const original=globalThis.vandraCapture;
 const canvas=new OffscreenCanvas(400,300),context=canvas.getContext('2d',{willReadFrequently:true});
 const decoder=new VideoDecoder({output(frame){context.drawImage(frame,0,0,400,300);frame.close();original(JSON.stringify({pixel:context.getImageData(%d,%d,1,1).data[0]>127}));},error(e){original(JSON.stringify({error:String(e)}));}});
 let configured=false;
 globalThis.vandraCapture=(payload)=>{
  original(payload);
  const p=JSON.parse(payload);
  if(!p.data)return;
  if(!configured){if(!p.key)return;decoder.configure({codec:p.codec,codedWidth:p.width,codedHeight:p.height,optimizeForLatency:true});configured=true;}
  decoder.decode(new EncodedVideoChunk({type:p.key?'key':'delta',timestamp:p.timestamp,data:Uint8Array.from(atob(p.data),c=>c.charCodeAt(0))}));
 };
 })()`, x, y), nil); err != nil {
		t.Fatal(err)
	}
	if err := p.StreamKey(ctx); err != nil {
		t.Fatal(err)
	}
	return pixels
}

// TestStoppedAnimationLatency is a small animation that stops on input and
// a paint elsewhere 60ms later. Chromium's capture sampler keeps the
// stopped animation's region and withholds the paint ~290ms unless a fresh
// frame is requested.
func TestStoppedAnimationLatency(t *testing.T) {
	if os.Getenv("VANDRA_BROWSER_MEASURE") != "1" {
		t.Skip("opt-in measurement")
	}
	b := launched(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	p, err := b.NewPage(ctx, `data:text/html,<style>@keyframes pulse{from{background:blue}to{background:green}}</style>
 <body style="margin:0;background:black"><div id="spin" style="position:absolute;left:10px;top:10px;width:40px;height:40px"></div>
 <div id="mark" style="position:absolute;left:150px;top:100px;width:100px;height:100px;background:black"></div><script>
 let n=0;const spin=document.getElementById('spin'),mark=document.getElementById('mark');
 function animate(){spin.style.animation='pulse 1s linear infinite alternate'}
 addEventListener('mousedown',()=>{spin.style.animation='none';const v=++n%2?'white':'black';setTimeout(()=>{mark.style.background=v},60)});
 animate();
 </script>`, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.SetViewport(ctx, Viewport{Width: 400, Height: 300, Scale: 1}); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Stream(ctx, 400, 300, streamFPS, 1_000_000, StreamCodecs, func(Piece, error) {}); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = p.Unstream(ctx) }()
	pixels := videoViewer(t, ctx, b, p, 200, 150)
	var samples []float64
	// The first is a warmup, as a viewer's join takes a snapshot.
	for i := range 9 {
		if err := p.Evaluate(ctx, "animate()", nil); err != nil {
			t.Fatal(err)
		}
		time.Sleep(1500 * time.Millisecond)
		for len(pixels) > 0 {
			<-pixels
		}
		start := time.Now()
		if err := p.Mouse(ctx, Mouse{Type: "mousePressed", X: 300, Y: 250, Button: "left", Buttons: 1, Clicks: 1}); err != nil {
			t.Fatal(err)
		}
		timeout := time.After(5 * time.Second)
	wait:
		for {
			select {
			case pixel := <-pixels:
				if pixel.white == (i%2 == 0) {
					if i > 0 {
						samples = append(samples, float64(pixel.at.Sub(start).Microseconds())/1000)
					}
					break wait
				}
			case <-timeout:
				t.Fatalf("sample %d: no matching pixel", i)
			}
		}
		if err := p.Mouse(ctx, Mouse{Type: "mouseReleased", X: 300, Y: 250, Button: "left", Clicks: 1}); err != nil {
			t.Fatal(err)
		}
	}
	sort.Float64s(samples)
	p50, p95 := samples[(len(samples)+1)/2-1], samples[(len(samples)*95+99)/100-1]
	t.Logf("stopped animation input-to-video-canvas n=%d p50=%.1fms p95=%.1fms", len(samples), p50, p95)
	if p50 > 200 {
		t.Fatalf("the paint after a stopped animation waited %.1fms", p50)
	}
}
