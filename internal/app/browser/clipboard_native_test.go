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
 for(const kind of ['copy','cut'])(location.hash==='#stopped'?document:window).addEventListener(kind,e=>{
  trusted=e.isTrusted;
  if(location.hash!=='#default'){
   e.preventDefault();
   if(location.hash!=='#cancel')e.clipboardData.setData('text/plain','custom '+kind);
   if(location.hash==='#clear')e.clipboardData.clearData();
   if(location.hash==='#replace'){e.clipboardData.clearData('text/plain');e.clipboardData.setData('text/plain','final '+kind)}
   if(location.hash==='#stopped')e.stopPropagation();
  }
 });
 </script>`))
	}))
	defer site.Close()
	for _, trial := range []struct {
		kind, hash, want string
		synthetic        bool
	}{
		{"copy", "", "custom copy", false},
		{"cut", "", "custom cut", false},
		{"cut", "#default", "original selection", false},
		{"copy", "#stopped", "custom copy", false},
		{"cut", "#stopped", "custom cut", false},
		{"copy", "#stopped", "custom copy", true},
		{"cut", "#clear", "", false},
		{"cut", "#replace", "final cut", false},
		{"cut", "#cancel", "", false},
	} {
		name := trial.kind + trial.hash
		if trial.synthetic {
			name += "/synthetic"
		}
		t.Run(name, func(t *testing.T) {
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
			if trial.synthetic {
				text, err := p.Copy(ctx)
				if err != nil || text != trial.want {
					t.Fatalf("copy returned %q: %v", text, err)
				}
			} else if err := p.Key(ctx, Key{Type: "rawKeyDown", Key: "x", Code: "KeyX", KeyCode: 88, Commands: []string{trial.kind}}); err != nil {
				t.Fatal(err)
			}
			if trial.hash != "#cancel" {
				select {
				case value := <-seen:
					if value != trial.want {
						t.Fatalf("%s broadcast %q, want %q", name, value, trial.want)
					}
				case <-ctx.Done():
					t.Fatal("no clipboard event")
				}
			}
			select {
			case value := <-seen:
				t.Fatalf("%s broadcast unexpected additional clipboard %q", name, value)
			case <-time.After(80 * time.Millisecond):
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			var result struct {
				Trusted bool
				Value   string
			}
			if err := p.Evaluate(ctx, `({trusted,value:document.getElementById('i').value})`, &result); err != nil {
				t.Fatal(err)
			}
			if result.Trusted == trial.synthetic {
				t.Fatalf("synthetic=%v, event trusted=%v", trial.synthetic, result.Trusted)
			}
			want := "original selection"
			if trial.hash == "#default" {
				want = ""
			}
			if result.Value != want {
				t.Fatalf("native %s left %q, want %q", trial.kind, result.Value, want)
			}
		})
	}
}
