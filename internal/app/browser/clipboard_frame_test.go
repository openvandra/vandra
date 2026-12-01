package browser

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestPasteIntoCrossOriginFrameKeepsTheParentClipboardPrivate(t *testing.T) {
	b := launched(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	inserted := make(chan string, 4)
	child := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			data, _ := io.ReadAll(io.LimitReader(r.Body, 1024))
			select {
			case inserted <- string(data):
			default:
			}
			return
		}
		editor := `<input style="width:250px;height:40px" oninput="report(this.value)">`
		if r.URL.Path == "/editable" {
			editor = `<div contenteditable style="width:250px;height:40px" oninput="report(this.textContent)"></div>`
		}
		_, _ = fmt.Fprintf(w, `<body style="margin:0">%s<script>function report(text){fetch('/result',{method:'POST',body:text})}</script>`, editor)
	}))
	defer child.Close()
	parent := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprintf(w, `<body style="margin:0"><iframe style="border:0;width:300px;height:100px" src="%s%s"></iframe>`, child.URL, r.URL.Path)
	}))
	defer parent.Close()
	for _, path := range []string{"/input", "/editable"} {
		t.Run(path, func(t *testing.T) {
			p, err := b.NewPage(ctx, parent.URL+path, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = p.Close(ctx) }()
			p.Settle(ctx, time.Second)
			if err := p.Evaluate(ctx, `navigator.clipboard.writeText('parent clipboard')`, nil); err != nil {
				t.Fatal(err)
			}
			for _, kind := range []string{"mousePressed", "mouseReleased"} {
				if err := p.Mouse(ctx, Mouse{Type: kind, X: 40, Y: 20, Button: "left", Clicks: 1}); err != nil {
					t.Fatal(err)
				}
			}
			if err := p.Paste(ctx, "private viewer paste"); err != nil {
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
				if value != "private viewer paste" {
					t.Fatalf("child got %q", value)
				}
			case <-ctx.Done():
				t.Fatal("focused cross-origin editor did not receive paste")
			}
		})
	}
}
