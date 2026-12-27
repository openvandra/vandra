package app

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app/browser"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// TestBrowserVideoCoordinates checks encoded pixels and input against fixed
// CSS targets, with the viewer in its own browser and a different viewport.
func TestBrowserVideoCoordinates(t *testing.T) {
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
	startsBrowsers(t)
	was := fixtureLife
	fixtureLife = 3 * time.Minute
	t.Cleanup(func() { fixtureLife = was })
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`<body style="margin:0;background:black"><script>
 window.armClick=()=>{window.clicked=new Promise(resolve=>document.addEventListener('click',e=>resolve(e.target.id),{once:true}))};
 for(const [id,x,y,color] of [['tl',0,0,'lime'],['tr',256,0,'red'],['bl',0,176,'blue'],['br',256,176,'white']]){
 const e=document.createElement('div');e.id=id;e.style.cssText=` + "`position:absolute;left:${x}px;top:${y}px;width:64px;height:64px;background:${color}`" + `;document.body.append(e);
 }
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
	if err := source.resize(ctx, &apppb.BrowserResize{Width: 320, Height: 240, DevicePixelRatio: 1}); err != nil {
		t.Fatal(err)
	}
	pixels := make(chan []int, 128)
	ch := newPipeChannel()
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
		if json.Unmarshal(e.Params, &event) != nil {
			return
		}
		if event.Name == "viewerInput" {
			var pointer apppb.BrowserPointer
			if json.Unmarshal([]byte(event.Payload), &pointer) != nil {
				return
			}
			data, _ := proto.Marshal(&apppb.BrowserInput{Kind: &apppb.BrowserInput_Pointer{Pointer: &pointer}})
			select {
			case ch.toServer <- data:
			case <-ctx.Done():
			}
			return
		}
		if event.Name != "measurePixel" {
			return
		}
		var colors []int
		if json.Unmarshal([]byte(event.Payload), &colors) != nil {
			return
		}
		select {
		case pixels <- colors:
		default:
		}
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	viewer.Settle(ctx, time.Second)
	if err := viewer.SetViewport(ctx, browser.Viewport{Width: 900, Height: 600, Scale: 1}); err != nil {
		t.Fatal(err)
	}
	if err := viewer.Call(ctx, "Runtime.addBinding", map[string]any{"name": "viewerInput"}, nil); err != nil {
		t.Fatal(err)
	}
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
 document.body.innerHTML='<canvas width="320" height="240" style="position:absolute;left:100px;top:80px;width:640px;height:480px"></canvas>';
 const canvas=document.querySelector('canvas'),context=canvas.getContext('2d',{willReadFrequently:true});
 for(const [event,type] of [['pointerdown','down'],['pointerup','up']])canvas.addEventListener(event,e=>{const r=canvas.getBoundingClientRect();viewerInput(JSON.stringify({type,x:(e.clientX-r.left)/r.width*320,y:(e.clientY-r.top)/r.height*240,button:'left',buttons:e.buttons,click_count:1}));});
 const decoder=new VideoDecoder({output(frame){context.drawImage(frame,0,0,320,240);frame.close();
 const colors=[];for(const [x,y] of [[16,16],[304,16],[16,224],[304,224]])colors.push(...context.getImageData(x,y,1,1).data.slice(0,3));measurePixel(JSON.stringify(colors));},error(e){measurePixel(JSON.stringify([]));}});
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
	// The view starts capture asynchronously. Wait for its first decoded frame
	// before requesting a keyframe; a fixed delay races extension startup.
	select {
	case <-pixels:
	case err := <-failures:
		t.Fatalf("view ended before its first frame: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}

	// Lossy codecs vary in color conversion; distinguish the calibration
	// colors without requiring exact RGB values after YUV encoding.
	expected := []int{0, 255, 0, 255, 0, 0, 0, 0, 255, 255, 255, 255}
	const calibrationWait = 10 * time.Second
	for _, dpr := range []float64{1, 2} {
		send(&apppb.BrowserInput{Kind: &apppb.BrowserInput_Resize{Resize: &apppb.BrowserResize{Width: 320, Height: 240, DevicePixelRatio: dpr}}})
		for until := time.Now().Add(calibrationWait); ; time.Sleep(10 * time.Millisecond) {
			var ratio float64
			if err := source.page.Evaluate(ctx, "devicePixelRatio", &ratio); err != nil {
				t.Fatal(err)
			}
			if ratio == dpr {
				break
			}
			if time.Now().After(until) {
				t.Fatalf("source DPR did not reach %v", dpr)
			}
		}
		// Change only the independent client's geometry after the source's.
		if err := viewer.SetViewport(ctx, browser.Viewport{Width: 1000, Height: 700, Scale: dpr}); err != nil {
			t.Fatal(err)
		}
		// Wait for the resized canvas to be laid out before requesting a frame.
		var ratio float64
		if err := viewer.Evaluate(ctx, `new Promise(resolve => requestAnimationFrame(() =>
 requestAnimationFrame(() => resolve(devicePixelRatio))))`, &ratio); err != nil || ratio != dpr {
			t.Fatalf("viewer DPR %.0f: got %v: %v", dpr, ratio, err)
		}
		for len(pixels) > 0 {
			<-pixels
		}
		if err := source.page.StreamKey(ctx); err != nil {
			t.Fatal(err)
		}
		deadline := time.NewTimer(calibrationWait)
		matched := false
		var last []int
		for !matched {
			select {
			case colors := <-pixels:
				last = colors
				matched = len(colors) == len(expected)
				for i, v := range colors {
					if i >= len(expected) || absCoordinate(v-expected[i]) > 64 {
						matched = false
						break
					}
				}
			case err := <-failures:
				t.Fatal(err)
			case <-deadline.C:
				t.Fatalf("DPR %.0f: calibrated corners not visible: %v", dpr, last)
			}
		}
		deadline.Stop()
		for _, target := range []struct {
			id   string
			x, y float64
		}{{"tl", 32, 32}, {"tr", 288, 32}, {"bl", 32, 208}, {"br", 288, 208}} {
			// Arm before the press. A wrong target must fail on the first click.
			if err := source.page.Evaluate(ctx, "armClick()", nil); err != nil {
				t.Fatalf("arming click on %s: %v", target.id, err)
			}
			// Same bounding-rectangle mapping used by BrowserRemote; the
			// displayed picture is scaled 2x and offset inside the client.
			for _, kind := range []string{"mousePressed", "mouseReleased"} {
				if err := viewer.Mouse(ctx, browser.Mouse{Type: kind, X: 100 + target.x*2, Y: 80 + target.y*2, Button: "left", Clicks: 1}); err != nil {
					t.Fatal(err)
				}
			}
			wait, cancel := context.WithTimeout(ctx, calibrationWait)
			var clicked string
			err := source.page.Evaluate(wait, "clicked", &clicked)
			cancel()
			if err != nil || clicked != target.id {
				t.Fatalf("DPR %.0f target %s: clicked %q: %v", dpr, target.id, clicked, err)
			}
		}
		t.Logf("DPR %.0f: all four decoded corner colors and clicks correct; source 320x240, independent viewer 1000x700", dpr)
	}
}

func absCoordinate(v int) int {
	if v < 0 {
		return -v
	}
	return v
}
