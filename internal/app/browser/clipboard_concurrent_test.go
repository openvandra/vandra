package browser

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestClipboardConcurrentCopiesKeepTheirOwnResult(t *testing.T) {
	b := launched(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`<body><script>let n=0;document.addEventListener('copy',e=>{e.preventDefault();e.clipboardData.setData('text/plain',String(++n))})</script>`))
	}))
	defer site.Close()
	p, err := b.NewPage(ctx, site.URL, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	p.Settle(ctx, time.Second)
	held := make(chan []byte, 1)
	b.c.wmu.Lock()
	send := b.c.send
	holding := true
	b.c.send = func(ctx context.Context, data []byte) error {
		if holding && bytes.Contains(data, []byte("__vandraClipboard.take")) {
			holding = false
			held <- bytes.Clone(data)
			return nil
		}
		return send(ctx, data)
	}
	b.c.wmu.Unlock()
	defer func() { b.c.wmu.Lock(); b.c.send = send; b.c.wmu.Unlock() }()
	type result struct {
		text string
		err  error
	}
	first, second := make(chan result, 1), make(chan result, 1)
	go func() { s, e := p.Copy(ctx); first <- result{s.Text, e} }()
	var delivery []byte
	select {
	case delivery = <-held:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	go func() { s, e := p.Copy(ctx); second <- result{s.Text, e} }()
	// Give a competing transaction time to replace the first one's armed slot.
	time.Sleep(100 * time.Millisecond)
	b.c.wmu.Lock()
	err = send(ctx, delivery)
	b.c.wmu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	for i, ch := range []chan result{first, second} {
		select {
		case got := <-ch:
			want := []string{"1", "2"}[i]
			if got.err != nil || got.text != want {
				t.Fatalf("copy %d: %q, %v; want %q", i, got.text, got.err, want)
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
}

func TestClipboardRejectsMissingOrGarbledPageResult(t *testing.T) {
	b := launched(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	p, err := b.NewPage(ctx, "about:blank", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{`undefined`, `null`, `{}`, `{text:42}`, `{text:null}`, `{text:'x'.repeat((1<<20)+1)}`} {
		if err := p.Evaluate(ctx, `window.__vandraClipboard={begin:()=>1,take:()=>(`+value+`)}`, nil); err != nil {
			t.Fatal(err)
		}
		_, copied, _ := p.ClipboardKey(ctx, Key{Type: "rawKeyDown", Key: "c", Code: "KeyC", KeyCode: 67})
		if copied {
			t.Fatalf("accepted page result %s", value)
		}
	}
}
