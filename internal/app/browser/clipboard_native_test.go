package browser

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestNativeClipboardWaitsForPageHandlers(t *testing.T) {
	b := launched(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`<body><input id=i value="original selection"><script>
 window.trusted=false;
 for(const kind of ['copy','cut'])addEventListener(kind,e=>{
  trusted=e.isTrusted;
  if(location.hash!=='#default'){e.preventDefault();e.clipboardData.setData('text/plain','custom '+kind)}
 });
 </script>`))
	}))
	defer site.Close()
	for _, trial := range []struct{ kind, hash, want string }{{"copy", "", "custom copy"}, {"cut", "", "custom cut"}, {"cut", "#default", "original selection"}} {
		t.Run(trial.kind+trial.hash, func(t *testing.T) {
			seen := make(chan string, 8)
			p, err := b.NewPage(ctx, site.URL+trial.hash, nil, func(s Seen) {
				if s.Kind == "clipboard" {
					select {
					case seen <- s.Text:
					default:
					}
				}
			})
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = p.Close(ctx) }()
			p.Settle(ctx, time.Second)
			if err := p.Evaluate(ctx, `document.getElementById('i').focus();document.getElementById('i').select()`, nil); err != nil {
				t.Fatal(err)
			}
			if err := p.Key(ctx, Key{Type: "rawKeyDown", Key: "x", Code: "KeyX", KeyCode: 88, Commands: []string{trial.kind}}); err != nil {
				t.Fatal(err)
			}
			select {
			case value := <-seen:
				if value != trial.want {
					t.Fatalf("native %s broadcast %q, want %q", trial.kind, value, trial.want)
				}
			case <-ctx.Done():
				t.Fatal("no native clipboard event")
			}
			var result struct {
				Trusted bool
				Value   string
			}
			if err := p.Evaluate(ctx, `({trusted,value:document.getElementById('i').value})`, &result); err != nil {
				t.Fatal(err)
			}
			if !result.Trusted {
				t.Fatal("clipboard event was not native")
			}
			want := "original selection"
			if trial.hash != "" {
				want = ""
			}
			if result.Value != want {
				t.Fatalf("native %s left %q, want %q", trial.kind, result.Value, want)
			}
		})
	}
}
