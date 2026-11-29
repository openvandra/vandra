package browser

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"image"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// A page of this machine asks for a microphone and camera; answered, it
// hears and sees what the Node passes it, or a file played as one.
func TestALocalPageHearsAndSeesWhatItIsGiven(t *testing.T) {
	b := launched(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`<script>
window.first = (track) => new MediaStreamTrackProcessor({ track }).readable.getReader().read().then(({ value }) => value);
window.asked = navigator.mediaDevices.getUserMedia({ audio: true, video: true });
</script>`))
	}))
	defer srv.Close()
	asks := make(chan Seen, 4)
	p, err := b.NewPage(ctx, srv.URL, func(Event) {}, func(s Seen) {
		if s.Kind == "media" {
			asks <- s
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	var ask Seen
	select {
	case ask = <-asks:
	case <-ctx.Done():
		t.Fatal("the page's asking was not seen")
	}
	if !ask.Audio || !ask.Video || ask.Ask == "" {
		t.Fatalf("asked %+v", ask)
	}
	if err := p.AnswerMedia(ctx, ask.Ask, MediaDevice, MediaDevice, ""); err != nil {
		t.Fatal(err)
	}
	if err := p.Evaluate(ctx, `window.asked.then((s) => {
		window.heard = first(s.getAudioTracks()[0]);
		window.seen = first(s.getVideoTracks()[0]);
	}).then(() => true)`, nil); err != nil {
		t.Fatal(err)
	}
	pcm := make([]byte, 960)
	for i := 0; i < len(pcm); i += 2 {
		binary.LittleEndian.PutUint16(pcm[i:], 1234)
	}
	var picture bytes.Buffer
	_ = jpeg.Encode(&picture, image.NewGray(image.Rect(0, 0, 64, 48)), nil)
	if err := p.FeedAudio(ctx, pcm, 24000); err != nil {
		t.Fatal(err)
	}
	if err := p.FeedVideo(ctx, picture.Bytes()); err != nil {
		t.Fatal(err)
	}
	var got struct {
		Rate   int `json:"rate"`
		Sample int `json:"sample"`
		Width  int `json:"width"`
	}
	if err := p.Evaluate(ctx, `(async () => {
		const a = await window.heard, v = await window.seen;
		const s = new Int16Array(a.numberOfFrames);
		a.copyTo(s, { planeIndex: 0, format: "s16" });
		return { rate: a.sampleRate, sample: s[0], width: v.codedWidth };
	})()`, &got); err != nil {
		t.Fatal(err)
	}
	if got.Rate != 24000 || got.Sample < 1232 || got.Sample > 1236 || got.Width != 64 {
		t.Fatalf("the page got %+v", got)
	}

	// A file as the microphone.
	wav := tone(16000, 1600, 4000)
	if err := p.LoadMedia(ctx, false, "audio/wav", wav); err != nil {
		t.Fatal(err)
	}
	if err := p.Evaluate(ctx, `window.again = navigator.mediaDevices.getUserMedia({ audio: true }); true`, nil); err != nil {
		t.Fatal(err)
	}
	select {
	case ask = <-asks:
	case <-ctx.Done():
		t.Fatal("the second asking was not seen")
	}
	if err := p.AnswerMedia(ctx, ask.Ask, MediaFile, MediaNone, ""); err != nil {
		t.Fatal(err)
	}
	var loud int
	if err := p.Evaluate(ctx, `window.again.then(async (s) => {
		const a = await first(s.getAudioTracks()[0]);
		const v = new Int16Array(a.numberOfFrames);
		a.copyTo(v, { planeIndex: 0, format: "s16" });
		return Math.max(...v.map(Math.abs));
	})`, &loud); err != nil {
		t.Fatal(err)
	}
	if loud < 3000 {
		t.Fatalf("the file played at %d", loud)
	}

	// Refused, the page is told so.
	if err := p.Evaluate(ctx, `window.third = navigator.mediaDevices.getUserMedia({ video: true }).then(() => "", (e) => e.name); true`, nil); err != nil {
		t.Fatal(err)
	}
	ask = <-asks
	if err := p.AnswerMedia(ctx, ask.Ask, MediaNone, MediaNone, "NotAllowedError"); err != nil {
		t.Fatal(err)
	}
	var refused string
	if err := p.Evaluate(ctx, `window.third`, &refused); err != nil || refused != "NotAllowedError" {
		t.Fatalf("refused as %q (%v)", refused, err)
	}
}

// tone is a WAV of n 16-bit mono samples at rate, a square wave of
// amplitude level.
func tone(rate, n, level int) []byte {
	var b bytes.Buffer
	w := func(v any) { _ = binary.Write(&b, binary.LittleEndian, v) }
	b.WriteString("RIFF")
	w(uint32(36 + 2*n))
	b.WriteString("WAVEfmt ")
	w(uint32(16))
	w(uint16(1))
	w(uint16(1))
	w(uint32(rate))
	w(uint32(2 * rate))
	w(uint16(2))
	w(uint16(16))
	b.WriteString("data")
	w(uint32(2 * n))
	for i := range n {
		v := int16(level)
		if i/20%2 == 1 {
			v = -v
		}
		w(v)
	}
	return b.Bytes()
}

// A page of a site elsewhere keeps the browser's own getUserMedia: its
// site could tell one replaced.
func TestASitesPageKeepsItsOwnMedia(t *testing.T) {
	b := launched(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	paused := make(chan string, 4)
	p, err := b.NewPage(ctx, "about:blank", func(e Event) {
		if e.Method != "Fetch.requestPaused" {
			return
		}
		var r struct {
			RequestID string `json:"requestId"`
		}
		_ = json.Unmarshal(e.Params, &r)
		paused <- r.RequestID
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Call(ctx, "Fetch.enable", map[string]any{"patterns": []map[string]any{{"urlPattern": "https://site.example/*"}}}, nil); err != nil {
		t.Fatal(err)
	}
	go func() {
		id := <-paused
		_ = p.Call(ctx, "Fetch.fulfillRequest", map[string]any{"requestId": id, "responseCode": 200,
			"body": base64.StdEncoding.EncodeToString([]byte("<p>site</p>"))}, nil)
	}()
	if err := p.Navigate(ctx, "https://site.example/"); err != nil {
		t.Fatal(err)
	}
	p.Settle(ctx, 10*time.Second)
	var native bool
	if err := p.Evaluate(ctx, `location.hostname === "site.example" &&
		navigator.mediaDevices.getUserMedia.toString().includes("[native code]") && !("__vandraMedia" in window)`, &native); err != nil || !native {
		t.Fatalf("the site's page has getUserMedia replaced (%v)", err)
	}
}
