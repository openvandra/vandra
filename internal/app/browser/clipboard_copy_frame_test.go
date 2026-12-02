package browser

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestClipboardCopyReadsTheFocusedCrossOriginFrame(t *testing.T) {
	b := launched(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	child := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`<body style="margin:0"><input value="embedded selection" style="width:250px;height:40px" onfocus="this.select()"><script>
 if(location.pathname==='/custom')document.addEventListener('copy',e=>{e.preventDefault();e.clipboardData.setData('text/plain','embedded custom');e.stopPropagation()});
 </script>`))
	}))
	defer child.Close()
	childURL := strings.Replace(child.URL, "127.0.0.1", "localhost", 1)
	parent := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		frame := fmt.Sprintf(`<iframe style="border:0;width:300px;height:100px" src="%s%s"></iframe>`, childURL, r.URL.Path)
		_, _ = fmt.Fprintf(w, `<body style="margin:0"><div id="host"></div><script>document.getElementById('host').attachShadow({mode:'closed'}).innerHTML=%q;</script>`, frame)
	}))
	defer parent.Close()
	for _, path := range []string{"/selection", "/custom"} {
		t.Run(path, func(t *testing.T) {
			p, err := b.NewPage(ctx, parent.URL+path, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = p.Close(ctx) }()
			p.Settle(ctx, time.Second)
			if err := p.Evaluate(ctx, `navigator.clipboard.writeText('parent private')`, nil); err != nil {
				t.Fatal(err)
			}
			for _, kind := range []string{"mousePressed", "mouseReleased"} {
				if err := p.Mouse(ctx, Mouse{Type: kind, X: 40, Y: 20, Button: "left", Clicks: 1}); err != nil {
					t.Fatal(err)
				}
			}
			if err := p.Key(ctx, Key{Type: "rawKeyDown", Key: "a", Code: "KeyA", KeyCode: 65, Commands: []string{"selectAll"}}); err != nil {
				t.Fatal(err)
			}
			other, err := b.NewPage(ctx, "about:blank", nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = other.Close(ctx) }()
			clip, err := p.Copy(ctx)
			text := clip.Text
			want := "embedded selection"
			if path == "/custom" {
				want = "embedded custom"
			}
			if err != nil || text != want {
				t.Fatalf("copy %q, want %q: %v", text, want, err)
			}
			var parentText string
			if err := p.Evaluate(ctx, `navigator.clipboard.readText()`, &parentText); err != nil || parentText != "parent private" {
				t.Fatalf("parent clipboard %q: %v", parentText, err)
			}
		})
	}
}
