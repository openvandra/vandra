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
   if(location.hash==='#bypass'){
    const iframe=document.createElement('iframe');document.body.append(iframe);
    iframe.contentWindow.DataTransfer.prototype.setData.call(e.clipboardData,'text/plain','bypassed custom');
   } else if(location.hash==='#script')navigator.clipboard.writeText('script '+kind);
   else if(location.hash!=='#cancel')e.clipboardData.setData('text/plain','custom '+kind);
   if(location.hash==='#slow'){const end=performance.now()+1200;while(performance.now()<end){}}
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
		menu             bool
	}{
		{"copy", "", "custom copy", false},
		{"cut", "", "custom cut", false},
		{"cut", "#default", "original selection", false},
		{"copy", "#stopped", "custom copy", false},
		{"cut", "#stopped", "custom cut", false},
		{"copy", "#stopped", "custom copy", true},
		{"cut", "#clear", "", false},
		{"cut", "#replace", "final cut", false},
		{"cut", "#cancel", "original selection", false},
		{"copy", "#bypass", "original selection", false},
		{"copy", "#script", "script copy", false},
		{"copy", "#slow", "", false},
	} {
		name := trial.kind + trial.hash
		if trial.menu {
			name += "/menu"
		}
		t.Run(name, func(t *testing.T) {
			seen := make(chan string, 8)
			p, err := b.NewPage(ctx, site.URL+trial.hash, nil, func(s Seen) {
				if s.Kind == "clipboard" {
					select {
					case seen <- "unexpected clipboard publication":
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
			copied := false
			var clip Clip
			if trial.menu {
				clip, err = p.Copy(ctx)
				copied = err == nil
			} else {
				letter, code, keyCode := "c", "KeyC", 67
				if trial.kind == "cut" {
					letter, code, keyCode = "x", "KeyX", 88
				}
				clip, copied, err = p.ClipboardKey(ctx, Key{Type: "rawKeyDown", Key: letter, Code: code, KeyCode: keyCode})
			}
			text := clip.Text
			wantResult := trial.hash != "#slow"
			if err != nil || copied != wantResult || text != trial.want {
				t.Fatalf("%s result %q copied=%v: %v", name, text, copied, err)
			}
			select {
			case value := <-seen:
				t.Fatalf("browser pushed clipboard text %q instead of a gesture response", value)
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
			if !result.Trusted {
				t.Fatalf("menu=%v, event trusted=%v", trial.menu, result.Trusted)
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
