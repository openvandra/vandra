package browser

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// The child can paint before the browser routes clicks to its frame.
// Report focus once. A second press while the report is in flight must
// not move the caret or clear a selection.
const frameEditorEvents = `<script>
 const editor = document.querySelector('input, [contenteditable]');
 const notify = event => fetch('?event=' + event);
 addEventListener('load', () => requestAnimationFrame(() => requestAnimationFrame(() => notify('painted'))));
 let focused = false;
 editor.onmousedown = e => { if (focused) e.preventDefault() };
 editor.onclick = () => {
   if (!focused && document.hasFocus() && document.activeElement === editor) {
     focused = true;
     notify('focused');
   }
 };
 </script>`

type frameEvents chan string

func (events frameEvents) report(r *http.Request) bool {
	event := r.URL.Query().Get("event")
	if event == "" {
		return false
	}
	select {
	case events <- r.URL.Path + ":" + event:
	case <-r.Context().Done():
	}
	return true
}

func (events frameEvents) await(t *testing.T, ctx context.Context, path, event string, click func()) {
	t.Helper()
	var next <-chan time.Time
	clicks := 0
	for {
		if click != nil && ctx.Err() == nil {
			click()
			clicks++
			next = time.After(200 * time.Millisecond)
		}
		select {
		case got := <-events:
			if got != path+":"+event {
				t.Fatalf("got %q waiting for %s:%s", got, path, event)
			}
			if clicks > 1 {
				t.Logf("%s reported focus after %d clicks", path, clicks)
			}
			return
		case <-next:
			next = nil
		case <-ctx.Done():
			t.Fatalf("waiting for %s:%s (clicks %d): %v", path, event, clicks, ctx.Err())
		}
	}
}

// Finish each press and release here so no click can follow selectAll
// or the single paste being tested.
func (events frameEvents) focus(t *testing.T, ctx context.Context, path string, p *Page, y float64) {
	t.Helper()
	events.await(t, ctx, path, "focused", func() {
		t.Helper()
		for _, kind := range []string{"mousePressed", "mouseReleased"} {
			if err := p.Mouse(ctx, Mouse{Type: kind, X: 40, Y: y, Button: "left", Clicks: 1}); err != nil {
				t.Fatalf("focusing %s (%s): %v", path, kind, err)
			}
		}
	})
}

func TestPasteIntoCrossOriginFrameKeepsTheParentClipboardPrivate(t *testing.T) {
	b := launched(t)
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	events := make(frameEvents, 2)
	inserted := make(chan string, 4)
	child := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if events.report(r) {
			return
		}
		if r.Method == http.MethodPost {
			data, _ := io.ReadAll(io.LimitReader(r.Body, 1024))
			select {
			case inserted <- string(data):
			default:
			}
			return
		}
		editor := `<input style="width:250px;height:40px" oninput="report(this.value,event.isTrusted)">`
		if r.URL.Path == "/editable" {
			editor = `<div contenteditable style="width:250px;height:40px" oninput="report(this.textContent,event.isTrusted)"></div>`
		}
		_, _ = fmt.Fprintf(w, `<body style="margin:0">%s<script>function report(text,trusted){fetch('/result',{method:'POST',body:JSON.stringify({text,trusted})})}</script>`, editor+frameEditorEvents)
	}))
	defer child.Close()
	parent := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		childURL := child.URL
		if r.URL.Path == "/closed-site" {
			childURL = strings.Replace(childURL, "127.0.0.1", "localhost", 1)
		}
		frame := fmt.Sprintf(`<iframe style="border:0;width:300px;height:100px" src="%s%s"></iframe>`, childURL, r.URL.Path)
		if strings.HasPrefix(r.URL.Path, "/closed") {
			_, _ = fmt.Fprintf(w, `<body style="margin:0"><div id="host"></div><script>document.getElementById('host').attachShadow({mode:'closed'}).innerHTML=%q;</script>`, frame)
		} else {
			_, _ = fmt.Fprintf(w, `<body style="margin:0">%s`, frame)
		}
	}))
	defer parent.Close()
	for _, path := range []string{"/input", "/editable", "/closed", "/closed-site"} {
		t.Run(path, func(t *testing.T) {
			p, err := b.NewPage(ctx, parent.URL+path, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = p.Close(ctx) }()
			events.await(t, ctx, path, "painted", nil)
			if err := p.Evaluate(ctx, `navigator.clipboard.writeText('parent clipboard')`, nil); err != nil {
				t.Fatal(err)
			}
			events.focus(t, ctx, path, p, 20)
			if err := p.Paste(ctx, Clip{Text: "private viewer paste"}); err != nil {
				t.Fatal(err)
			}
			var clipboard string
			if err := p.Evaluate(ctx, `navigator.clipboard.readText()`, &clipboard); err != nil {
				t.Fatal(err)
			}
			if clipboard != "parent clipboard" {
				t.Fatalf("parent read embedded editor's clipboard: %q", clipboard)
			}
			select {
			case value := <-inserted:
				var input struct {
					Text    string
					Trusted bool
				}
				if err := json.Unmarshal([]byte(value), &input); err != nil {
					t.Fatal(err)
				}
				if input.Text != "private viewer paste" || !input.Trusted {
					t.Fatalf("child got %+v", input)
				}
			case <-ctx.Done():
				t.Fatal("focused cross-origin editor did not receive paste")
			}
		})
	}
}
