package app

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Bowl42/vandra/internal/app/browser"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"google.golang.org/protobuf/proto"
)

type viewPixel struct {
	white bool
	at    time.Time
}

// TestBrowserViewLatency includes the Node's input queue, video queue,
// channel serialization and a WebCodecs canvas viewer. The test channel is
// local: Network transport and physical display scanout are excluded.
func TestBrowserViewLatency(t *testing.T) {
	if os.Getenv("VANDRA_BROWSER_MEASURE") != "1" {
		t.Skip("opt-in measurement")
	}
	dir := t.TempDir()
	if from := os.Getenv("VANDRA_TEST_BROWSER_DIR"); from != "" {
		if err := os.Symlink(filepath.Join(from, "chrome"), filepath.Join(dir, "chrome")); err != nil {
			t.Fatal(err)
		}
	}
	found, ok := browser.Find(dir)
	if !ok {
		t.Skip("no Chromium-based browser")
	}
	was := fixtureLife
	fixtureLife = 3 * time.Minute
	t.Cleanup(func() { fixtureLife = was })
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`<body style="margin:0;height:5000px;background:black"><input autofocus><script>
 let n=0;function mark(){document.body.style.background=++n%2?'white':'black'}
 for(const e of ['keydown','mousedown','wheel','mousemove'])addEventListener(e,mark);
 </script>`))
	}))
	defer site.Close()
	f := newFixtureWith(t, func(g *gate) Agent { return g }, func(a *App) { a.Browser = dir })
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	row, err := f.app.browse.open(ctx, site.URL)
	if err != nil {
		t.Fatal(err)
	}
	source, err := f.app.browse.tab(row.GetId())
	if err != nil {
		t.Fatal(err)
	}
	source.page.Settle(ctx, time.Second)
	if err := source.resize(ctx, &apppb.BrowserResize{Width: 400, Height: 300, DevicePixelRatio: 1}); err != nil {
		t.Fatal(err)
	}
	pixels := make(chan viewPixel, 128)
	var count, keys atomic.Int64
	// The viewer is a separate browser, as on a real client. Sharing its
	// window and CDP pipe with the source changes what the capture measures.
	client, err := browser.Launch(ctx, found.Path, filepath.Join(t.TempDir(), "profile"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close() }()
	viewer, err := client.NewPage(ctx, site.URL+"/viewer", func(e browser.Event) {
		if e.Method != "Runtime.bindingCalled" {
			return
		}
		var event struct{ Name, Payload string }
		if json.Unmarshal(e.Params, &event) != nil || event.Name != "measurePixel" {
			return
		}
		count.Add(1)
		select {
		case pixels <- viewPixel{white: event.Payload == "true", at: time.Now()}:
		default:
		}
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	viewer.Settle(ctx, time.Second)
	for _, method := range []string{"Runtime.addBinding", "Runtime.enable"} {
		var params any
		if method == "Runtime.addBinding" {
			params = map[string]any{"name": "measurePixel"}
		}
		if err := viewer.Call(ctx, method, params, nil); err != nil {
			t.Fatal(err)
		}
	}
	if err := viewer.Evaluate(ctx, `(() => {
 const canvas=new OffscreenCanvas(400,300),context=canvas.getContext('2d',{willReadFrequently:true});
 const decoder=new VideoDecoder({output(frame){context.drawImage(frame,0,0,400,300);frame.close();measurePixel(String(context.getImageData(350,200,1,1).data[0]>127));},error(){}});
 let config='';
 window.piece=(p)=>{
  const next=p.codec+' '+p.width+'x'+p.height;
  if(next!==config){if(!p.key)return;decoder.configure({codec:p.codec,codedWidth:p.width,codedHeight:p.height,optimizeForLatency:true});config=next;}
  decoder.decode(new EncodedVideoChunk({type:p.key?'key':'delta',timestamp:p.timestamp,data:Uint8Array.from(atob(p.data),c=>c.charCodeAt(0))}));
 };
 })()`, nil); err != nil {
		t.Fatal(err)
	}
	// Bring the source forward without involving the client's window.
	if err := source.page.Call(ctx, "Page.bringToFront", nil, nil); err != nil {
		t.Fatal(err)
	}

	ch := newPipeChannel()
	payload, _ := proto.Marshal(&apppb.BrowserView{Tab: row.GetId(), Codecs: browser.StreamCodecs})
	failures := make(chan error, 2)
	go func() { failures <- f.app.browse.viewBrowser(ctx, member, payload, ch.server()) }()
	go func() {
		for {
			select {
			case data := <-ch.toClient:
				var s apppb.BrowserScreen
				if err := proto.Unmarshal(data, &s); err != nil {
					failures <- err
					return
				}
				v := s.GetVideo()
				if v != nil && v.GetKey() {
					keys.Add(1)
				}
				if v == nil {
					continue
				}
				raw, _ := json.Marshal(map[string]any{"codec": v.GetCodec(), "key": v.GetKey(), "width": v.GetCodedWidth(), "height": v.GetCodedHeight(), "timestamp": v.GetTimestamp(), "data": v.GetData()})
				if err := viewer.Evaluate(ctx, "window.piece("+string(raw)+")", nil); err != nil {
					failures <- err
					return
				}
			case <-ctx.Done():
				return
			}
		}
	}()
	send := func(in *apppb.BrowserInput) {
		t.Helper()
		data, _ := proto.Marshal(in)
		select {
		case ch.toServer <- data:
		case err := <-failures:
			t.Fatalf("view ended: %v", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	select {
	case <-pixels:
	case err := <-failures:
		t.Fatal(err)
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
			if err := source.page.Evaluate(ctx, `document.querySelector('input')?.remove();document.body.insertAdjacentHTML('beforeend','<div id="bands" style="position:absolute;inset:0 0 auto;height:5000px;background:repeating-linear-gradient(black 0 10px,white 10px 20px)"></div>');scrollTo(0,0)`, nil); err != nil {
				t.Fatal(err)
			}
		}
		if kind == "dragging" {
			send(&apppb.BrowserInput{Kind: &apppb.BrowserInput_Pointer{Pointer: &apppb.BrowserPointer{Type: "down", X: 200, Y: 100, Button: "left", Buttons: 1, ClickCount: 1}}})
		}
		var samples []float64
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
			if err := source.page.Evaluate(ctx, expression, &before); err != nil {
				t.Fatal(err)
			}
			start := time.Now()
			switch kind {
			case "typing":
				send(&apppb.BrowserInput{Kind: &apppb.BrowserInput_Key{Key: &apppb.BrowserKey{Type: "down", Key: "a", Text: "a"}}})
			case "clicking":
				send(&apppb.BrowserInput{Kind: &apppb.BrowserInput_Pointer{Pointer: &apppb.BrowserPointer{Type: "down", X: 200, Y: 100, Button: "left", Buttons: 1, ClickCount: 1}}})
			case "scrolling":
				send(&apppb.BrowserInput{Kind: &apppb.BrowserInput_Wheel{Wheel: &apppb.BrowserWheel{X: 200, Y: 100, DeltaX: 1, DeltaY: 10}}})
			case "dragging":
				send(&apppb.BrowserInput{Kind: &apppb.BrowserInput_Pointer{Pointer: &apppb.BrowserPointer{Type: "move", X: float64(200 + i), Y: 100, Buttons: 1}}})
			}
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
				case err := <-failures:
					t.Fatalf("view ended: %v", err)
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
			}
		measured:
			switch kind {
			case "typing":
				send(&apppb.BrowserInput{Kind: &apppb.BrowserInput_Key{Key: &apppb.BrowserKey{Type: "up", Key: "a"}}})
			case "clicking":
				send(&apppb.BrowserInput{Kind: &apppb.BrowserInput_Pointer{Pointer: &apppb.BrowserPointer{Type: "up", X: 200, Y: 100, Button: "left", ClickCount: 1}}})
			}
		}
		if kind == "dragging" {
			send(&apppb.BrowserInput{Kind: &apppb.BrowserInput_Pointer{Pointer: &apppb.BrowserPointer{Type: "up", X: 249, Y: 100, Button: "left", ClickCount: 1}}})
		}
		if contentScroll {
			if err := source.page.Evaluate(ctx, "document.getElementById('bands').remove()", nil); err != nil {
				t.Fatal(err)
			}
			t.Log("scroll marker: content displacement")
		}
		sort.Float64s(samples)
		t.Logf("%s input-to-view-canvas n=%d p50=%.1fms p95=%.1fms", kind, len(samples), samples[(len(samples)+1)/2-1], samples[(len(samples)*95+99)/100-1])
	}
	if err := source.page.Evaluate(ctx, `window.animation=setInterval(mark,16)`, nil); err != nil {
		t.Fatal(err)
	}
	start, frames := time.Now(), count.Load()
	select {
	case <-time.After(2 * time.Second):
	case err := <-failures:
		t.Fatalf("view ended: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	t.Logf("received key frames %d", keys.Load())
	t.Logf("view canvas %.1f frames/s", float64(count.Load()-frames)/time.Since(start).Seconds())
}
