package app

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Bowl42/vandra/internal/app/browser"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// A page of this machine asks for a microphone: a viewer gives theirs and
// the page hears what they send; an agent's file needs nobody.
func TestALocalPageHasAViewersMicrophoneOrAnAgentsFile(t *testing.T) {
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
		_, _ = io.WriteString(w, `<title>Mic</title><script>
window.loudest = (s) => new MediaStreamTrackProcessor({ track: s.getAudioTracks()[0] }).readable.getReader().read()
  .then(({ value }) => { const v = new Int16Array(value.numberOfFrames); value.copyTo(v, { planeIndex: 0, format: "s16" }); return Math.max(...v.map(Math.abs)); });
window.heard = navigator.mediaDevices.getUserMedia({ audio: true }).then(loudest);
</script>`)
	}))
	defer site.Close()
	f := newFixtureWith(t, func(g *gate) Agent { return g }, func(a *App) { a.Browser = dir })
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	args, _ := proto.Marshal(&apppb.BrowserOpen{Url: site.URL})
	b, err := browserOpener{f.app.browse}.Query(ctx, member, args)
	if err != nil {
		t.Fatal(err)
	}
	var tb apppb.BrowserTab
	_ = proto.Unmarshal(b, &tb)
	tab, err := f.app.browse.tab(tb.GetId())
	if err != nil {
		t.Fatal(err)
	}

	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		var row apppb.BrowserTab
		_ = proto.Unmarshal(f.rows(browserTabsName)[tb.GetId()], &row)
		if row.GetTitle() == "Mic" && !row.GetLoading() {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("listed as %v", &row)
		}
	}
	ch := newPipeChannel()
	view, _ := proto.Marshal(&apppb.BrowserView{Tab: tb.GetId()})
	go func() { _ = f.app.browse.viewBrowser(ctx, member, view, ch.server()) }()
	send := func(in *apppb.BrowserInput) {
		data, _ := proto.Marshal(in)
		ch.toServer <- data
	}
	media := func(want func(*apppb.BrowserMedia) bool) *apppb.BrowserMedia {
		t.Helper()
		for {
			select {
			case data := <-ch.toClient:
				var s apppb.BrowserScreen
				_ = proto.Unmarshal(data, &s)
				if m := s.GetMedia(); m != nil && want(m) {
					return m
				}
			case <-ctx.Done():
				t.Fatal("not asked")
			}
		}
	}
	ask := media(func(m *apppb.BrowserMedia) bool { return m.GetAsk() != "" })
	if !ask.GetAskAudio() || ask.GetAskVideo() {
		t.Fatalf("asked %v", ask)
	}
	send(&apppb.BrowserInput{Kind: &apppb.BrowserInput_MediaAnswer{MediaAnswer: &apppb.BrowserMediaAnswer{
		Ask: ask.GetAsk(), Audio: apppb.BrowserMediaSource_BROWSER_MEDIA_SOURCE_DEVICE}}})
	media(func(m *apppb.BrowserMedia) bool { return m.GetSendAudio() && m.GetAsk() == "" })
	pcm := make([]byte, 960)
	for i := 0; i < len(pcm); i += 2 {
		binary.LittleEndian.PutUint16(pcm[i:], 2000)
	}
	var loud int
	for deadline := time.Now().Add(10 * time.Second); loud == 0; time.Sleep(50 * time.Millisecond) {
		send(&apppb.BrowserInput{Kind: &apppb.BrowserInput_MediaChunk{MediaChunk: &apppb.BrowserMediaChunk{Data: pcm, SampleRate: 24000}}})
		_ = tab.page.Evaluate(ctx, `Promise.race([window.heard, new Promise((r) => setTimeout(() => r(0), 20))])`, &loud)
		if time.Now().After(deadline) {
			t.Fatal("the page heard nothing")
		}
	}
	if loud < 1990 {
		t.Fatalf("the page heard %d", loud)
	}

	// An agent's file: the next asking is answered with it at once.
	wav := filepath.Join(t.TempDir(), "voice.wav")
	if err := os.WriteFile(wav, testTone(), 0o600); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(map[string]string{"page": tb.GetId(), "microphone": wav})
	if out, err := f.app.toolFuncs["browser_media"](ctx, "s1", nil, raw); err != nil || !strings.Contains(out, "will have") {
		t.Fatalf("browser_media: %q %v", out, err)
	}
	if err := tab.page.Evaluate(ctx, `navigator.mediaDevices.getUserMedia({ audio: true }).then(loudest)`, &loud); err != nil || loud < 3000 {
		t.Fatalf("the page heard the file at %d (%v)", loud, err)
	}
	raw, _ = json.Marshal(map[string]string{"page": tb.GetId(), "microphone": "voice.wav"})
	if _, err := f.app.toolFuncs["browser_media"](ctx, "s1", nil, raw); err == nil {
		t.Fatal("a relative path was taken")
	}
}

// testTone is a WAV of a tenth of a second of a loud square wave.
func testTone() []byte {
	const rate, n = 16000, 1600
	var b []byte
	le := binary.LittleEndian
	b = append(b, "RIFF"...)
	b = le.AppendUint32(b, 36+2*n)
	b = append(b, "WAVEfmt "...)
	b = le.AppendUint32(b, 16)
	b = le.AppendUint16(b, 1)
	b = le.AppendUint16(b, 1)
	b = le.AppendUint32(b, rate)
	b = le.AppendUint32(b, 2*rate)
	b = le.AppendUint16(b, 2)
	b = le.AppendUint16(b, 16)
	b = append(b, "data"...)
	b = le.AppendUint32(b, 2*n)
	for i := range n {
		v := int16(4000)
		if i/20%2 == 1 {
			v = -v
		}
		b = le.AppendUint16(b, uint16(v))
	}
	return b
}
