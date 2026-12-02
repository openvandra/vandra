package app

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Bowl42/vandra/internal/app/browser"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// TestBrowserScrollAtScreenPixels measures, each second, the pieces a
// viewer gets and their width while a 1920x1080@2x page of text scrolls
// in Auto, through the Node's stream. Run with VANDRA_BROWSER_MEASURE=1.
func TestBrowserScrollAtScreenPixels(t *testing.T) {
	if os.Getenv("VANDRA_BROWSER_MEASURE") != "1" {
		t.Skip("opt-in measurement")
	}
	dir := t.TempDir()
	if from := os.Getenv("VANDRA_TEST_BROWSER_DIR"); from != "" {
		if err := os.Symlink(filepath.Join(from, "chrome"), filepath.Join(dir, "chrome")); err != nil {
			t.Fatal(err)
		}
	}
	if _, ok := browser.Find(dir); !ok {
		t.Skip("no Chromium-based browser")
	}
	was := fixtureLife
	fixtureLife = 2 * time.Minute
	t.Cleanup(func() { fixtureLife = was })
	text := strings.Repeat("lorem ipsum dolor sit amet consectetur adipiscing elit sed do eiusmod tempor. ", 3000)
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprintf(w, `<body style="margin:0;font:16px sans-serif">%s`, text)
	}))
	defer site.Close()
	f := newFixtureWith(t, func(g *gate) Agent { return g }, func(a *App) { a.Browser = dir })
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	row, err := f.app.browse.open(ctx, site.URL)
	if err != nil {
		t.Fatal(err)
	}
	ch := newPipeChannel()
	payload, _ := proto.Marshal(&apppb.BrowserView{Tab: row.GetId(), Codecs: []string{browser.H264}})
	go func() { _ = f.app.browse.viewBrowser(ctx, member, payload, ch.server()) }()
	var mu sync.Mutex
	pieces, width := 0, int32(0)
	go func() {
		for {
			select {
			case data := <-ch.toClient:
				var s apppb.BrowserScreen
				if proto.Unmarshal(data, &s) == nil && s.GetVideo() != nil {
					mu.Lock()
					pieces++
					width = s.GetVideo().GetCodedWidth()
					mu.Unlock()
				}
			case <-ctx.Done():
				return
			}
		}
	}()
	send := func(in *apppb.BrowserInput) {
		data, _ := proto.Marshal(in)
		select {
		case ch.toServer <- data:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	send(&apppb.BrowserInput{Kind: &apppb.BrowserInput_Viewing{Viewing: true}})
	send(&apppb.BrowserInput{Kind: &apppb.BrowserInput_Resize{Resize: &apppb.BrowserResize{Width: 1920, Height: 1080, DevicePixelRatio: 2}}})
	time.Sleep(3 * time.Second)
	var counts []string
	total, end := 0, time.Now().Add(12*time.Second)
	for second := time.Now().Add(time.Second); time.Now().Before(end); {
		send(&apppb.BrowserInput{Kind: &apppb.BrowserInput_Wheel{Wheel: &apppb.BrowserWheel{X: 400, Y: 400, DeltaY: 40}}})
		time.Sleep(33 * time.Millisecond)
		if time.Now().After(second) {
			second = second.Add(time.Second)
			mu.Lock()
			counts = append(counts, fmt.Sprintf("%d@%d", pieces, width))
			total += pieces
			pieces = 0
			mu.Unlock()
		}
	}
	t.Logf("pieces a second @ width, scrolling 12s: %s; mean %.1f", strings.Join(counts, " "), float64(total)/float64(len(counts)))
}
