package browser

import (
	"bytes"
	"context"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestClipboardCarriesRichFormatsOnlyFromTheGesture(t *testing.T) {
	b := launched(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`<body><p id=p>Plain <b>bold</b></p><div id=e contenteditable style="min-height:20px"></div><script>
 window.own=false;
 document.addEventListener('copy',e=>{if(own)navigator.clipboard.writeText('own text')});
 document.addEventListener('paste',e=>{const f=e.clipboardData.files[0];window.pasted={text:e.clipboardData.getData('text/plain'),html:e.clipboardData.getData('text/html'),png:f?f.type+':'+f.size:''}});
 </script>`))
	}))
	defer srv.Close()
	p, err := b.NewPage(ctx, srv.URL, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	p.Settle(ctx, time.Second)
	// The browser's clipboard is reached through the capture extension's
	// page, which a stream opens.
	if _, err := p.Stream(ctx, 400, 300, streamFPS, 1_000_000, StreamCodecs, func(Piece, error) {}); err != nil {
		t.Skip("pages cannot be streamed here:", err)
	}
	defer func() { _ = p.Unstream(ctx) }()
	copyKey := Key{Type: "rawKeyDown", Key: "c", Code: "KeyC", KeyCode: 67}
	if err := p.Evaluate(ctx, `getSelection().selectAllChildren(document.getElementById('p'))`, nil); err != nil {
		t.Fatal(err)
	}
	clip, copied, err := p.ClipboardKey(ctx, copyKey)
	if err != nil || !copied || clip.Text != "Plain bold" || !strings.Contains(clip.HTML, "<b") {
		t.Fatalf("copied %v %+v: %v", copied, clip, err)
	}
	_, session := b.capture.sessions()
	var left string
	if err := b.evaluate(ctx, session, `navigator.clipboard.readText()`, &left); err != nil || left != "" {
		t.Fatalf("the browser's clipboard kept %q: %v", left, err)
	}
	// What another writer left there, even with the very text the page
	// chooses for itself, is not the gesture's.
	if err := b.evaluate(ctx, session, `navigator.clipboard.write([new ClipboardItem({'text/plain':new Blob(['own text'],{type:'text/plain'}),'text/html':new Blob(['<i>stale</i>'],{type:'text/html'})})])`, nil); err != nil {
		t.Fatal(err)
	}
	if err := p.Evaluate(ctx, `own=true;getSelection().removeAllRanges()`, nil); err != nil {
		t.Fatal(err)
	}
	clip, copied, err = p.ClipboardKey(ctx, copyKey)
	if err != nil || !copied || clip.Text != "own text" || clip.HTML != "" || clip.PNG != nil {
		t.Fatalf("page's own copy %v %+v: %v", copied, clip, err)
	}

	// A copy that comes to nothing still leaves the clipboard empty.
	if err := b.evaluate(ctx, session, `navigator.clipboard.writeText('left over')`, nil); err != nil {
		t.Fatal(err)
	}
	if err := p.Evaluate(ctx, `own=false`, nil); err != nil {
		t.Fatal(err)
	}
	if _, copied, err = p.ClipboardKey(ctx, copyKey); err != nil || copied {
		t.Fatalf("an empty copy copied %v: %v", copied, err)
	}
	if err := b.evaluate(ctx, session, `navigator.clipboard.readText()`, &left); err != nil || left != "" {
		t.Fatalf("the browser's clipboard kept %q: %v", left, err)
	}

	var picture bytes.Buffer
	if err := png.Encode(&picture, image.NewGray(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	if err := p.Evaluate(ctx, `document.getElementById('e').focus()`, nil); err != nil {
		t.Fatal(err)
	}
	paste := Clip{Text: "plain", HTML: `<b>bold</b><img src=x onerror="window.ran=1">`, PNG: picture.Bytes()}
	if err := p.Paste(ctx, paste); err != nil {
		t.Fatal(err)
	}
	var got struct {
		Pasted struct{ Text, HTML, PNG string }
		Shown  string
		Ran    bool
	}
	if err := p.Evaluate(ctx, `new Promise(r=>setTimeout(()=>r({pasted,shown:document.getElementById('e').innerHTML,ran:!!window.ran}),100))`, &got); err != nil {
		t.Fatal(err)
	}
	if got.Pasted.Text != "plain" || got.Pasted.HTML != paste.HTML || got.Pasted.PNG != "image/png:"+strconv.Itoa(picture.Len()) {
		t.Fatalf("page was pasted %+v", got.Pasted)
	}
	if !strings.Contains(got.Shown, "<b>bold</b>") || strings.Contains(got.Shown, "onerror") || got.Ran {
		t.Fatalf("pasted HTML became %q, ran %v", got.Shown, got.Ran)
	}
	// Without the Sanitizer API, the plain text goes in instead.
	var editor struct {
		Result struct {
			ID string `json:"objectId"`
		} `json:"result"`
	}
	if err := p.Call(ctx, "Runtime.evaluate", map[string]any{"expression": `delete Element.prototype.setHTML;const e=document.getElementById('e');e.textContent='';e.focus();e`}, &editor); err != nil || editor.Result.ID == "" {
		t.Fatalf("editor %+v: %v", editor, err)
	}
	if err := p.Call(ctx, "Runtime.callFunctionOn", map[string]any{"objectId": editor.Result.ID, "functionDeclaration": pasteClipboard,
		"arguments": []map[string]any{{"value": "plain"}, {"value": "<b>bold</b>"}, {"value": ""}}}, nil); err != nil {
		t.Fatal(err)
	}
	if err := p.Evaluate(ctx, `document.getElementById('e').innerHTML`, &got.Shown); err != nil || got.Shown != "plain" {
		t.Fatalf("without the Sanitizer API the editor holds %q: %v", got.Shown, err)
	}
	for _, over := range []Clip{
		{Text: "x", HTML: strings.Repeat("x", maxClipboardHTML+1)},
		{Text: "x", PNG: make([]byte, maxClipboardPNG+1)},
		{Text: "\xff"},
	} {
		if err := p.Paste(ctx, over); err == nil {
			t.Fatal("pasted a clip past its limits")
		}
	}
}
