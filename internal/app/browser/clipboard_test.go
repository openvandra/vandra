package browser

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestClipboardRoundTrips(t *testing.T) {
	b := launched(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`<body style="margin:0;cursor:grab"><input id=i style="width:200px;height:40px"><script>
 document.addEventListener('copy',e=>{e.preventDefault();e.clipboardData.setData('text/plain','custom copy')});
 document.addEventListener('paste',e=>{window.pasted=e.clipboardData.getData('text/plain')});
 </script>`))
	}))
	defer srv.Close()
	seen := make(chan Seen, 32)
	p, err := b.NewPage(ctx, srv.URL, nil, func(s Seen) {
		select {
		case seen <- s:
		default:
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	p.Settle(ctx, time.Second)
	if err := p.Evaluate(ctx, `navigator.clipboard.writeText("script copy")`, nil); err != nil {
		t.Fatal(err)
	}
	var local string
	if err := p.Evaluate(ctx, `navigator.clipboard.readText()`, &local); err != nil || local != "script copy" {
		t.Fatalf("virtual clipboard %q: %v", local, err)
	}
	clip, err := p.Copy(ctx)
	text := clip.Text
	if err != nil || text != "custom copy" {
		t.Fatalf("copy %q: %v", text, err)
	}
	if err := p.Evaluate(ctx, `document.getElementById("i").focus()`, nil); err != nil {
		t.Fatal(err)
	}
	if err := p.Paste(ctx, Clip{Text: "viewer paste"}); err != nil {
		t.Fatal(err)
	}
	var value struct{ Input, Pasted, Read string }
	if err := p.Evaluate(ctx, `(async()=>({input:document.getElementById("i").value,pasted:window.pasted,read:await navigator.clipboard.readText()}))()`, &value); err != nil {
		t.Fatal(err)
	}
	if value.Input != "viewer paste" || value.Pasted != value.Input || value.Read != value.Input {
		t.Fatalf("paste %+v", value)
	}
	if err := p.Paste(ctx, Clip{Text: strings.Repeat("x", maxClipboard+1)}); err == nil {
		t.Fatal("oversized clipboard accepted")
	}
	var rejected bool
	if err := p.Evaluate(ctx, `navigator.clipboard.writeText("x".repeat((1<<20)+1)).then(()=>false,()=>true)`, &rejected); err != nil || !rejected {
		t.Fatalf("oversized script clipboard rejected=%v: %v", rejected, err)
	}
	if err := p.Evaluate(ctx, `document.addEventListener("paste", e => e.preventDefault()); document.getElementById("i").value="kept"`, nil); err != nil {
		t.Fatal(err)
	}
	if err := p.Paste(ctx, Clip{Text: "cancelled paste"}); err != nil {
		t.Fatal(err)
	}
	var kept string
	if err := p.Evaluate(ctx, `document.getElementById("i").value`, &kept); err != nil || kept != "kept" {
		t.Fatalf("cancelled paste inserted %q: %v", kept, err)
	}
	stopped, stop := context.WithCancel(ctx)
	stop()
	if err := p.Paste(stopped, Clip{Text: "cancelled"}); err != context.Canceled {
		t.Fatalf("cancelled paste: %v", err)
	}
	for len(seen) > 0 {
		if s := <-seen; s.Kind == "clipboard" {
			t.Fatal("browser pushed unsolicited clipboard text")
		}
	}

}
