package app

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/Bowl42/vandra/internal/app/browser"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func TestADeviceThatDecodesVideoIsStreamedThePage(t *testing.T) {
	dir := t.TempDir()
	if from := os.Getenv("VANDRA_TEST_BROWSER_DIR"); from != "" {
		if err := os.Symlink(filepath.Join(from, "chrome"), filepath.Join(dir, "chrome")); err != nil {
			t.Fatal(err)
		}
	}
	if _, ok := browser.Find(dir); !ok {
		t.Skip("no Chromium-based browser on this machine")
	}
	startsBrowsers(t)
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `<title>Moving</title><style>div{position:absolute;width:40px;height:40px;background:red;animation:m .5s linear infinite alternate}@keyframes m{to{left:200px}}</style><div></div>`)
	}))
	defer site.Close()
	f := newFixtureWith(t, func(g *gate) Agent { return g }, func(a *App) { a.Browser = dir })
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	args, _ := proto.Marshal(&apppb.BrowserOpen{Url: site.URL})
	raw, err := browserOpener{f.app.browse}.Query(ctx, member, args)
	if err != nil {
		t.Fatal(err)
	}
	var tb apppb.BrowserTab
	if err := proto.Unmarshal(raw, &tb); err != nil {
		t.Fatal(err)
	}

	ch := newPipeChannel()
	view, _ := proto.Marshal(&apppb.BrowserView{Tab: tb.GetId(), Codecs: []string{"avc1.42E01F", browser.VP9}})
	served := make(chan error, 1)
	go func() { served <- f.app.browse.viewBrowser(ctx, member, view, ch.server()) }()
	resize := func(w, h int32) {
		data, _ := proto.Marshal(&apppb.BrowserInput{Kind: &apppb.BrowserInput_Resize{Resize: &apppb.BrowserResize{Width: w, Height: h, DevicePixelRatio: 2}}})
		ch.toServer <- data
	}
	// streamed waits for a key piece of the size asked for, then pieces
	// after it as often as the page moves: a page no screen shows is
	// otherwise captured about twice a second.
	streamed := func(w, h int32) {
		t.Helper()
		keyed, after := false, 0
		var at time.Time
		for after < 10 {
			var data []byte
			select {
			case data = <-ch.toClient:
			case err := <-served:
				t.Fatalf("the view ended: %v", err)
			case <-ctx.Done():
				t.Fatalf("streamed at %dx%d: a key piece %v, %d after it", w, h, keyed, after)
			}
			var s apppb.BrowserScreen
			if err := proto.Unmarshal(data, &s); err != nil {
				t.Fatal(err)
			}
			v := s.GetVideo()
			switch {
			case v == nil:
			case v.GetKey() && v.GetCodedWidth() == 2*w && v.GetCodedHeight() == 2*h && v.GetWidth() == float64(w) && v.GetHeight() == float64(h):
				if v.GetCodec() != browser.VP9 || len(v.GetData()) == 0 {
					t.Fatalf("a key piece of %q, %d bytes", v.GetCodec(), len(v.GetData()))
				}
				keyed, at = true, time.Now()
			case keyed && !v.GetKey():
				after++
			}
		}
		if took := time.Since(at); took > 2*time.Second {
			t.Fatalf("%d pieces after the key piece took %v", after, took)
		}
	}
	// Streamed at first at the size pages are laid out at, then, once
	// the viewer says its own, again at that.
	resize(320, 240)
	streamed(320, 240)

	tab, err := f.app.browse.tab(tb.GetId())
	if err != nil {
		t.Fatal(err)
	}
	tab.mu.Lock()
	casting := tab.casting
	tab.mu.Unlock()
	if casting {
		t.Fatal("frames go to a viewer that takes video")
	}
	// A page that stops moving is encoded about once a second, and as
	// often as it moves once it moves again.
	animate := func(on string) {
		t.Helper()
		if err := tab.page.Evaluate(ctx, `document.querySelector("div").style.animationPlayState=`+on, nil); err != nil {
			t.Fatal(err)
		}
	}
	pieces := func(d time.Duration) int {
		n := 0
		for wait := time.After(d); ; {
			select {
			case data := <-ch.toClient:
				var s apppb.BrowserScreen
				if proto.Unmarshal(data, &s) == nil && s.GetVideo() != nil {
					n++
				}
				continue
			case <-wait:
			}
			return n
		}
	}
	animate(`"paused"`)
	pieces(500 * time.Millisecond)
	if n := pieces(2 * time.Second); n > 6 {
		t.Fatalf("%d pieces of a page at rest", n)
	}
	animate(`"running"`)
	if n := pieces(time.Second); n < 10 {
		t.Fatalf("%d pieces of a page moving again", n)
	}
	act, _ := proto.Marshal(&apppb.BrowserAct{Tab: tb.GetId(), Kind: &apppb.BrowserAct_Close{Close: true}})
	go func() {
		for range ch.toClient {
		}
	}()
	if _, err := (browserActor{f.app.browse}).Query(ctx, member, act); err != nil {
		t.Fatal(err)
	}
	refusedAs(t, "not_found", <-served)
}

func TestAViewerBehindWaitsForAKeyPiece(t *testing.T) {
	piece := func(key bool, size int) *apppb.BrowserScreen {
		return &apppb.BrowserScreen{Kind: &apppb.BrowserScreen_Video{Video: &apppb.BrowserVideo{Key: key, Data: make([]byte, size)}}}
	}
	v := newViewer()
	if v.piece(piece(false, 10), false) || len(v.take()) != 0 {
		t.Fatal("a piece before any key piece is queued")
	}
	v.piece(piece(true, 10), true)
	behind := false
	for range maxPieces + 1 {
		behind = behind || v.piece(piece(false, 10), false)
	}
	if !behind {
		t.Fatal("a viewer past its bound is not behind")
	}
	if n := len(v.take()); n != 0 {
		t.Fatalf("%d pieces wait for a viewer behind", n)
	}
	if v.piece(piece(false, 10), false); len(v.take()) != 0 {
		t.Fatal("a viewer behind takes pieces before a key piece")
	}
	if v.piece(piece(false, maxPiecesSize+1), false) {
		t.Fatal("a viewer waiting for a key piece is behind again")
	}
	v.piece(piece(true, 10), true)
	v.piece(piece(false, 10), false)
	if got := v.take(); len(got) != 1 || !got[0].GetVideo().GetKey() {
		t.Fatalf("after a key piece, %d pieces wait", len(got))
	}
	if got := v.take(); len(got) != 1 || got[0].GetVideo().GetKey() {
		t.Fatal("the next delta was lost")
	}
	// Frames are of the past once its video goes.
	v.put("frame", &apppb.BrowserScreen{Kind: &apppb.BrowserScreen_Frame{Frame: &apppb.BrowserFrame{}}})
	if len(v.take()) != 0 {
		t.Fatal("a frame goes to a viewer its video reaches")
	}
}

func TestViewersAreStreamedInACodecTheyAllDecode(t *testing.T) {
	both, vp9, frames := newViewer(), newViewer(), newViewer()
	both.codecs = streamable([]string{browser.VP9, "hev1.1.6.L93.B0", browser.H264})
	vp9.codecs = streamable([]string{browser.VP9})
	for _, v := range []*viewer{both, vp9} {
		v.video = true
	}
	if !slices.Equal(both.codecs, []string{browser.H264, browser.VP9}) {
		t.Fatalf("streamable in %v", both.codecs)
	}
	tb := &tab{viewers: map[*viewer]struct{}{both: {}, frames: {}}}
	if got := tb.codecsLocked(); !slices.Equal(got, both.codecs) {
		t.Fatalf("alone, in %v", got)
	}
	tb.viewers[vp9] = struct{}{}
	if got := tb.codecsLocked(); !slices.Equal(got, []string{browser.VP9}) {
		t.Fatalf("with one that decodes VP9 only, in %v", got)
	}
}

// Control state can overtake unsent video even when a transport is slow.
func TestCursorOvertakesVideoBacklog(t *testing.T) {
	v := newViewer()
	piece := func(key bool) *apppb.BrowserScreen {
		return &apppb.BrowserScreen{Kind: &apppb.BrowserScreen_Video{Video: &apppb.BrowserVideo{Key: key, Data: []byte{1}}}}
	}
	v.piece(piece(true), true)
	v.piece(piece(false), false)
	v.piece(piece(false), false)
	first := v.take()
	if len(first) != 1 || !first[0].GetVideo().GetKey() {
		t.Fatal("no initial key piece")
	}
	v.put("cursor", &apppb.BrowserScreen{Kind: &apppb.BrowserScreen_Cursor{Cursor: "grab"}})
	next := v.take()
	if len(next) != 2 || next[0].GetCursor() != "grab" || next[1].GetVideo() == nil {
		t.Fatal("cursor did not overtake video")
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if len(v.pieces) != 1 || v.piecesSize != 1 {
		t.Fatal("unsent video escaped queue accounting")
	}
}
