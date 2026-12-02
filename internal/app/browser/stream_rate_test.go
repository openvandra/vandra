package browser

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestStreamRates measures what a stream sends, in bits and pieces a
// second, while a page idles, is typed into, scrolls and plays a video,
// at a laptop's and a 2x screen's sizes, with the browser's processor
// time. Run with VANDRA_BROWSER_MEASURE=1; VANDRA_STREAM_CODEC names the
// one codec to stream in, if set, and VANDRA_STREAM_MODE the picture, as
// the Node plans it: "auto" (the default), "auto-30", "auto-css",
// "save-data" or "sharp".
func TestStreamRates(t *testing.T) {
	if os.Getenv("VANDRA_BROWSER_MEASURE") != "1" {
		t.Skip("opt-in measurement")
	}
	b := launched(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(streamRatePage))
	}))
	defer srv.Close()
	p, err := b.NewPage(ctx, srv.URL, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	p.Settle(ctx, time.Second)
	codecs := StreamCodecs
	if c := os.Getenv("VANDRA_STREAM_CODEC"); c != "" {
		codecs = []string{c}
		// One not streamed in yet, as AV1, is measured all the same.
		was := StreamCodecs
		StreamCodecs = append(slices.Clone(was), c)
		defer func() { StreamCodecs = was }()
	}
	for _, size := range []Viewport{{Width: 1280, Height: 800, Scale: 1}, {Width: 1920, Height: 1080, Scale: 2}} {
		if err := p.SetViewport(ctx, size); err != nil {
			t.Fatal(err)
		}
		w, h, fps, rate := modePlan(os.Getenv("VANDRA_STREAM_MODE"), size)
		for _, scenario := range []string{"idle", "typing", "scrolling", "video"} {
			var mu sync.Mutex
			var bytes, pieces, keys int
			var codec string
			// Typing has the caret blink; the others none.
			focus := "blur"
			if scenario == "typing" {
				focus = "focus"
			}
			if err := p.Evaluate(ctx, `scrollTo(0,0);document.getElementById('t').`+focus+`()`, nil); err != nil {
				t.Fatal(err)
			}
			if scenario == "video" {
				if err := p.Evaluate(ctx, `play()`, nil); err != nil {
					t.Fatal(err)
				}
			}
			if err := p.Stream(ctx, w, h, rate, codecs, func(piece Piece, err error) {
				if err != nil {
					return
				}
				mu.Lock()
				bytes += len(piece.Data)
				pieces++
				codec = piece.Codec
				if piece.Key {
					keys++
				}
				mu.Unlock()
			}); err != nil {
				t.Fatal(err)
			}
			if fps < streamFPS {
				if err := p.StreamFPS(ctx, fps); err != nil {
					t.Fatal(err)
				}
			}
			time.Sleep(time.Second)
			mu.Lock()
			bytes, pieces, keys = 0, 0, 0
			mu.Unlock()
			cpu := browserCPU(t, b)
			start := time.Now()
			for i := 0; time.Since(start) < 5*time.Second; i++ {
				switch scenario {
				case "typing":
					_ = p.Key(ctx, Key{Type: "keyDown", Key: "a", Text: "a"})
					_ = p.Key(ctx, Key{Type: "keyUp", Key: "a"})
					time.Sleep(100 * time.Millisecond)
				case "scrolling":
					_ = p.Mouse(ctx, Mouse{Type: "mouseWheel", X: 200, Y: 400, DeltaY: 40})
					time.Sleep(33 * time.Millisecond)
				default:
					time.Sleep(100 * time.Millisecond)
				}
			}
			elapsed := time.Since(start).Seconds()
			cpu = (browserCPU(t, b) - cpu) / elapsed * 100
			mu.Lock()
			t.Logf("%s %s %dx%d@%d %s: %.0f kbit/s, %.1f pieces/s, %d keys, cpu %.0f%%", os.Getenv("VANDRA_STREAM_MODE"), codec, w, h, fps, scenario, float64(bytes)*8/elapsed/1000, float64(pieces)/elapsed, keys, cpu)
			mu.Unlock()
			if err := p.Unstream(ctx); err != nil {
				t.Fatal(err)
			}
		}
		if err := p.Evaluate(ctx, `location.reload()`, nil); err != nil {
			t.Fatal(err)
		}
		p.Settle(ctx, time.Second)
	}
}

// streamRatePage has text to type into and scroll, and a "video": a canvas
// drawn anew 30 times a second, a shape moving over noise, once it plays.
const streamRatePage = `<body style="margin:0;font:16px sans-serif">
 <canvas id=v width=640 height=360 style="display:block"></canvas><textarea id=t style="width:90%;height:120px"></textarea>
 <div id=text></div><script>
 const words='lorem ipsum dolor sit amet consectetur adipiscing elit sed do eiusmod tempor'.split(' ');
 let s='';for(let i=0;i<4000;i++)s+=words[i%words.length]+(i%17?' ':'. ');document.getElementById('text').textContent=s.repeat(3);
 const c=document.getElementById('v').getContext('2d');let f=0,playing=false;
 function draw(){f++;const img=c.createImageData(640,360);for(let i=0;i<img.data.length;i+=4){const n=(i*7+f*131)%251;img.data[i]=n;img.data[i+1]=(n*3+f)%256;img.data[i+2]=(n*5)%256;img.data[i+3]=255}c.putImageData(img,0,0);c.fillStyle='white';c.beginPath();c.arc(320+200*Math.sin(f/15),180+100*Math.cos(f/11),40,0,7);c.fill()}
 draw();window.play=()=>{if(!playing){playing=true;setInterval(draw,33)}};
 </script>`

// browserCPU is the processor seconds the browser's processes took, as ps
// tells, where it does.
func browserCPU(t *testing.T, b *Browser) float64 {
	if b.cmd == nil {
		return 0
	}
	out, err := exec.Command("ps", "-A", "-o", "pid=,ppid=,time=").Output()
	if err != nil {
		t.Skip("no ps:", err)
	}
	parent, cpu := map[int]int{}, map[int]float64{}
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Fields(line)
		if len(f) != 3 {
			continue
		}
		pid, _ := strconv.Atoi(f[0])
		parent[pid], _ = strconv.Atoi(f[1])
		var secs float64
		for _, part := range strings.Split(f[2], ":") {
			v, _ := strconv.ParseFloat(part, 64)
			secs = secs*60 + v
		}
		cpu[pid] = secs
	}
	var sum float64
	for pid, secs := range cpu {
		for q := pid; q > 1; q = parent[q] {
			if q == b.cmd.Process.Pid {
				sum += secs
				break
			}
		}
	}
	return sum
}

// modePlan is a stream's size, frames and bits a second at size, in mode,
// as the Node plans them.
func modePlan(mode string, size Viewport) (w, h, fps, rate int) {
	scale, fps := size.Scale, streamFPS
	switch mode {
	case "save-data":
		scale, fps = min(scale, 1), 15
	case "auto-30":
		fps = 30
	case "auto-css":
		scale, fps = min(scale, 1), 30
	}
	w, h = int(float64(size.Width)*scale), int(float64(size.Height)*scale)
	switch mode {
	case "save-data":
		rate = min(max(w*h/2, 300_000), 1_000_000)
	case "sharp":
		rate = min(max(w*h*4, 2_000_000), 12_000_000)
	default:
		rate = min(max(w*h*2, 1_000_000), 6_000_000) * fps / streamFPS
	}
	return w, h, fps, rate
}
